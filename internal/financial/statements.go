package financial

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// GetAccountStatement generates a ledger-derived statement for an account (or a
// single wallet within that account) over the inclusive-start, exclusive-end
// window [from, to]. Opening balance, period totals, and closing balance are
// computed directly from immutable ledger.journal_entries.
func (s *Service) GetAccountStatement(ctx context.Context, p Principal, accountID, walletID string, from, to time.Time) (AccountStatement, error) {
	if !isValidUUID(accountID) || !to.After(from) {
		return AccountStatement{}, ErrInvalidInput
	}
	if walletID != "" && !isValidUUID(walletID) {
		return AccountStatement{}, ErrInvalidInput
	}

	var accNumber, ownerID, tenantID, currency string
	err := s.db.QueryRow(ctx, `
		SELECT account_number, owner_user_id::text, coalesce(tenant_id::text,''), trim(currency)
		FROM accounts.accounts
		WHERE id = $1::uuid`, accountID).
		Scan(&accNumber, &ownerID, &tenantID, &currency)
	if err != nil {
		return AccountStatement{}, mapPGError(err)
	}
	if err := s.canAccessOwner(ctx, p, "account.read", accountID, ownerID, tenantID); err != nil {
		return AccountStatement{}, err
	}

	stmt := AccountStatement{
		AccountID:     accountID,
		AccountNumber: accNumber,
		WalletID:      walletID,
		Currency:      currency,
		From:          from.UTC(),
		To:            to.UTC(),
		Entries:       make([]StatementEntry, 0),
		GeneratedAt:   time.Now().UTC(),
	}

	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return AccountStatement{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Opening balance prior to `from` (atomic snapshot with period entries).
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE WHEN je.side = la.normal_balance THEN je.amount ELSE -je.amount END), 0)
		FROM ledger.journal_entries je
		JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
		JOIN accounts.wallets w ON w.ledger_account_id = la.id
		WHERE w.account_id = $1::uuid
		  AND ($2 = '' OR w.id = nullif($2,'')::uuid)
		  AND je.posted_at < $3`,
		accountID, walletID, from.UTC()).Scan(&stmt.OpeningBalance)
	if err != nil {
		return AccountStatement{}, err
	}

	rows, err := tx.Query(ctx, `
		SELECT jt.id::text, jt.reference, coalesce(jt.external_reference,''), jt.journal_type,
		       w.id::text, je.ledger_account_id::text, je.side, je.amount,
		       CASE WHEN je.side = la.normal_balance THEN je.amount ELSE -je.amount END AS signed_delta,
		       je.balance_after, coalesce(nullif(je.description,''), jt.description), je.posted_at
		FROM ledger.journal_entries je
		JOIN ledger.journal_transactions jt ON jt.id = je.journal_id
		JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
		JOIN accounts.wallets w ON w.ledger_account_id = la.id
		WHERE w.account_id = $1::uuid
		  AND ($2 = '' OR w.id = nullif($2,'')::uuid)
		  AND je.posted_at >= $3
		  AND je.posted_at < $4
		ORDER BY je.posted_at ASC, je.id ASC`,
		accountID, walletID, from.UTC(), to.UTC())
	if err != nil {
		return AccountStatement{}, err
	}
	defer rows.Close()

	runningDelta := int64(0)
	for rows.Next() {
		var e StatementEntry
		if err := rows.Scan(&e.JournalID, &e.JournalReference, &e.ExternalReference, &e.JournalType,
			&e.WalletID, &e.LedgerAccountID, &e.Side, &e.Amount, &e.SignedDelta,
			&e.BalanceAfter, &e.Description, &e.PostedAt); err != nil {
			return AccountStatement{}, err
		}
		if e.Side == SideDebit {
			stmt.TotalDebits += e.Amount
		} else {
			stmt.TotalCredits += e.Amount
		}
		runningDelta += e.SignedDelta
		stmt.Entries = append(stmt.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return AccountStatement{}, err
	}
	stmt.ClosingBalance = stmt.OpeningBalance + runningDelta
	return stmt, nil
}
