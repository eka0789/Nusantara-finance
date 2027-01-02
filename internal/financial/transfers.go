package financial

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/nusantara-finance/nusantara-finance/internal/money"
)

type lockedWalletContext struct {
	walletID        string
	accountID       string
	ownerUserID     string
	tenantID        string
	ledgerAccountID string
	currency        string
	walletStatus    string
	accountStatus   string
}

func loadAndLockWallets(ctx context.Context, tx pgx.Tx, walletIDs []string) (map[string]lockedWalletContext, error) {
	sorted := append([]string(nil), walletIDs...)
	sort.Strings(sorted)

	// Step 1: Discover and lock accounts in deterministic account_id ASC order.
	accRows, err := tx.Query(ctx, `
		SELECT DISTINCT w.account_id::text
		FROM accounts.wallets w
		WHERE w.id = ANY($1::uuid[])
		ORDER BY 1 ASC`, sorted)
	if err != nil {
		return nil, mapPGError(err)
	}
	var accountIDs []string
	for accRows.Next() {
		var id string
		if err := accRows.Scan(&id); err != nil {
			accRows.Close()
			return nil, err
		}
		accountIDs = append(accountIDs, id)
	}
	accRows.Close()
	if err := accRows.Err(); err != nil {
		return nil, err
	}
	if len(accountIDs) == 0 {
		return nil, ErrNotFound
	}
	if _, err := tx.Exec(ctx, `
		SELECT id FROM accounts.accounts
		WHERE id = ANY($1::uuid[])
		ORDER BY id ASC
		FOR UPDATE`, accountIDs); err != nil {
		return nil, mapPGError(err)
	}

	// Step 2: Lock wallets in deterministic wallet_id ASC order.
	rows, err := tx.Query(ctx, `
		SELECT w.id::text, w.account_id::text, w.owner_user_id::text, coalesce(w.tenant_id::text,''),
		       w.ledger_account_id::text, trim(w.currency), w.status, a.status
		FROM accounts.wallets w
		JOIN accounts.accounts a ON a.id = w.account_id
		WHERE w.id = ANY($1::uuid[])
		ORDER BY w.id ASC
		FOR UPDATE OF w`, sorted)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := make(map[string]lockedWalletContext, len(sorted))
	for rows.Next() {
		var item lockedWalletContext
		if err := rows.Scan(&item.walletID, &item.accountID, &item.ownerUserID, &item.tenantID,
			&item.ledgerAccountID, &item.currency, &item.walletStatus, &item.accountStatus); err != nil {
			return nil, err
		}
		out[item.walletID] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) != len(sorted) {
		return nil, ErrNotFound
	}
	return out, nil
}

func checkAccountActive(w lockedWalletContext) error {
	if w.accountStatus == AccountStatusFrozen || w.walletStatus == WalletStatusFrozen {
		return ErrAccountFrozen
	}
	if w.accountStatus != AccountStatusActive || w.walletStatus != WalletStatusActive {
		return ErrAccountClosed
	}
	return nil
}

func checkDebitLimitsTx(ctx context.Context, tx pgx.Tx, accountID string, amount int64) error {
	var singleLim, dailyLim, monthlyLim int64
	err := tx.QueryRow(ctx, `
		SELECT single_debit_limit, daily_debit_limit, monthly_debit_limit
		FROM accounts.account_limits
		WHERE account_id = $1::uuid`, accountID).Scan(&singleLim, &dailyLim, &monthlyLim)
	if err != nil {
		return mapPGError(err)
	}
	if amount > singleLim {
		return fmt.Errorf("%w: exceeds single debit limit", ErrLimitExceeded)
	}

	var dailyUsed, monthlyUsed int64
	err = tx.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN je.posted_at >= date_trunc('day', now()) THEN je.amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN je.posted_at >= date_trunc('month', now()) THEN je.amount ELSE 0 END), 0)
		FROM ledger.journal_entries je
		JOIN accounts.wallets w ON w.ledger_account_id = je.ledger_account_id
		WHERE w.account_id = $1::uuid
		  AND je.currency = w.currency
		  AND je.side = 'DEBIT'
		  AND je.posted_at >= date_trunc('month', now())`, accountID).Scan(&dailyUsed, &monthlyUsed)
	if err != nil {
		return err
	}

	dailyNext, err := money.SafeAdd(dailyUsed, amount)
	if err != nil || dailyNext > dailyLim {
		return fmt.Errorf("%w: exceeds daily debit limit", ErrLimitExceeded)
	}
	monthlyNext, err := money.SafeAdd(monthlyUsed, amount)
	if err != nil || monthlyNext > monthlyLim {
		return fmt.Errorf("%w: exceeds monthly debit limit", ErrLimitExceeded)
	}
	return nil
}

func checkCreditLimitsTx(ctx context.Context, tx pgx.Tx, accountID, ledgerAccountID string, amount int64) error {
	var dailyCreditLim, maxBalanceLim int64
	err := tx.QueryRow(ctx, `
		SELECT daily_credit_limit, max_balance_limit
		FROM accounts.account_limits
		WHERE account_id = $1::uuid`, accountID).Scan(&dailyCreditLim, &maxBalanceLim)
	if err != nil {
		return mapPGError(err)
	}

	var dailyCredited int64
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(je.amount), 0)
		FROM ledger.journal_entries je
		JOIN accounts.wallets w ON w.ledger_account_id = je.ledger_account_id
		WHERE w.account_id = $1::uuid
		  AND je.currency = w.currency
		  AND je.side = 'CREDIT'
		  AND je.posted_at >= date_trunc('day', now())`, accountID).Scan(&dailyCredited)
	if err != nil {
		return err
	}
	dailyNext, err := money.SafeAdd(dailyCredited, amount)
	if err != nil || dailyNext > dailyCreditLim {
		return fmt.Errorf("%w: exceeds daily credit limit", ErrLimitExceeded)
	}

	var currentBalance int64
	err = tx.QueryRow(ctx, `SELECT posted_balance FROM ledger.balance_projections WHERE ledger_account_id = $1::uuid`, ledgerAccountID).
		Scan(&currentBalance)
	if err != nil {
		return mapPGError(err)
	}
	nextBal, err := money.SafeAdd(currentBalance, amount)
	if err != nil || nextBal > maxBalanceLim {
		return fmt.Errorf("%w: exceeds maximum balance limit", ErrLimitExceeded)
	}
	return nil
}

func systemFundingAccountID(ctx context.Context, tx pgx.Tx, currency string) (string, error) {
	code := fmt.Sprintf("SYS-1010-%s", strings.ToUpper(strings.TrimSpace(currency)))
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM ledger.ledger_accounts WHERE code = $1`, code).Scan(&id)
	if err != nil {
		return "", mapPGError(err)
	}
	return id, nil
}

// FundWallet credits a customer wallet by posting a balanced double-entry
// FUNDING journal against the platform funding nostro account (SYS-1010-{CCY}).
func (s *Service) FundWallet(ctx context.Context, p Principal, walletID string, amount int64, idempotencyKey, description string) (JournalTransaction, error) {
	if !isValidUUID(walletID) || amount <= 0 || strings.TrimSpace(idempotencyKey) == "" {
		return JournalTransaction{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "ledger.post", walletID, p.UserID, p.TenantID); err != nil {
		return JournalTransaction{}, err
	}
	if strings.TrimSpace(description) == "" {
		description = "Wallet funding"
	}

	reqHash, err := hashPayload(map[string]any{
		"walletId":    walletID,
		"amount":      amount,
		"description": description,
	})
	if err != nil {
		return JournalTransaction{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return JournalTransaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	const idemScope = "wallet.fund"
	if err := lockIdempotencyScope(ctx, tx, idemScope, idempotencyKey); err != nil {
		return JournalTransaction{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash); err != nil {
		return JournalTransaction{}, err
	} else if found {
		var prev JournalTransaction
		if err := json.Unmarshal(cached, &prev); err != nil {
			return JournalTransaction{}, err
		}
		return prev, nil
	}

	lockedWallets, err := loadAndLockWallets(ctx, tx, []string{walletID})
	if err != nil {
		return JournalTransaction{}, err
	}
	w := lockedWallets[walletID]
	if err := checkAccountActive(w); err != nil {
		return JournalTransaction{}, err
	}
	if err := checkCreditLimitsTx(ctx, tx, w.accountID, w.ledgerAccountID, amount); err != nil {
		return JournalTransaction{}, err
	}

	fundingLA, err := systemFundingAccountID(ctx, tx, w.currency)
	if err != nil {
		return JournalTransaction{}, err
	}

	jrn, err := postJournalTx(ctx, tx, p, PostJournalRequest{
		Reference:      generateReference("FND"),
		JournalType:    JournalTypeFunding,
		Currency:       w.currency,
		Description:    description,
		IdempotencyKey: idempotencyKey,
		Metadata: map[string]any{
			"walletId":  w.walletID,
			"accountId": w.accountID,
		},
		Entries: []JournalEntryInput{
			{LedgerAccountID: fundingLA, Side: SideDebit, Amount: amount, Description: "Platform funding asset"},
			{LedgerAccountID: w.ledgerAccountID, Side: SideCredit, Amount: amount, Description: description},
		},
	}, "", false)
	if err != nil {
		return JournalTransaction{}, err
	}

	if err := saveIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash, 201, jrn, jrn.ID); err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	return jrn, nil
}

// DebitWallet debits a customer wallet by posting a balanced double-entry
// WITHDRAWAL journal against the platform funding nostro account (SYS-1010-{CCY}),
// enforcing account limits and no-overspending under row locks.
func (s *Service) DebitWallet(ctx context.Context, p Principal, walletID string, amount int64, idempotencyKey, description string) (JournalTransaction, error) {
	if !isValidUUID(walletID) || amount <= 0 || strings.TrimSpace(idempotencyKey) == "" {
		return JournalTransaction{}, ErrInvalidInput
	}
	if strings.TrimSpace(description) == "" {
		description = "Wallet debit"
	}

	reqHash, err := hashPayload(map[string]any{
		"walletId":    walletID,
		"amount":      amount,
		"description": description,
	})
	if err != nil {
		return JournalTransaction{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return JournalTransaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	idemScope := "wallet.debit:" + p.UserID
	if err := lockIdempotencyScope(ctx, tx, idemScope, idempotencyKey); err != nil {
		return JournalTransaction{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash); err != nil {
		return JournalTransaction{}, err
	} else if found {
		var prev JournalTransaction
		if err := json.Unmarshal(cached, &prev); err != nil {
			return JournalTransaction{}, err
		}
		return prev, nil
	}

	lockedWallets, err := loadAndLockWallets(ctx, tx, []string{walletID})
	if err != nil {
		return JournalTransaction{}, err
	}
	w := lockedWallets[walletID]
	if err := s.canAccessOwner(ctx, p, "transfer.create", w.walletID, w.ownerUserID, w.tenantID); err != nil {
		return JournalTransaction{}, err
	}
	if err := checkAccountActive(w); err != nil {
		return JournalTransaction{}, err
	}
	if err := checkDebitLimitsTx(ctx, tx, w.accountID, amount); err != nil {
		return JournalTransaction{}, err
	}

	fundingLA, err := systemFundingAccountID(ctx, tx, w.currency)
	if err != nil {
		return JournalTransaction{}, err
	}

	jrn, err := postJournalTx(ctx, tx, p, PostJournalRequest{
		Reference:      generateReference("WDR"),
		JournalType:    JournalTypeWithdrawal,
		Currency:       w.currency,
		Description:    description,
		IdempotencyKey: idempotencyKey,
		Metadata: map[string]any{
			"walletId":  w.walletID,
			"accountId": w.accountID,
		},
		Entries: []JournalEntryInput{
			{LedgerAccountID: w.ledgerAccountID, Side: SideDebit, Amount: amount, Description: description},
			{LedgerAccountID: fundingLA, Side: SideCredit, Amount: amount, Description: "Platform funding settlement"},
		},
	}, "", false)
	if err != nil {
		return JournalTransaction{}, err
	}

	if err := saveIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash, 201, jrn, jrn.ID); err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	return jrn, nil
}

// Transfer atomically transfers funds between two wallets of the same currency
// using deterministic PostgreSQL row locking, double-entry ledger posting,
// account limits enforcement, idempotency, outbox, and audit logging.
func (s *Service) Transfer(ctx context.Context, p Principal, sourceWalletID, destWalletID string, amount int64, idempotencyKey, description string) (Transfer, error) {
	if !isValidUUID(sourceWalletID) || !isValidUUID(destWalletID) || sourceWalletID == destWalletID ||
		amount <= 0 || strings.TrimSpace(idempotencyKey) == "" {
		return Transfer{}, ErrInvalidInput
	}
	if strings.TrimSpace(description) == "" {
		description = "Internal transfer"
	}

	reqHash, err := hashPayload(map[string]any{
		"sourceWalletId":      sourceWalletID,
		"destinationWalletId": destWalletID,
		"amount":              amount,
		"description":         description,
	})
	if err != nil {
		return Transfer{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Transfer{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	idemScope := "transactions.transfer:" + p.UserID
	if err := lockIdempotencyScope(ctx, tx, idemScope, idempotencyKey); err != nil {
		return Transfer{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash); err != nil {
		return Transfer{}, err
	} else if found {
		var prev Transfer
		if err := json.Unmarshal(cached, &prev); err != nil {
			return Transfer{}, err
		}
		return prev, nil
	}

	lockedWallets, err := loadAndLockWallets(ctx, tx, []string{sourceWalletID, destWalletID})
	if err != nil {
		return Transfer{}, err
	}
	src := lockedWallets[sourceWalletID]
	dst := lockedWallets[destWalletID]

	if err := s.canAccessOwner(ctx, p, "transfer.create", src.walletID, src.ownerUserID, src.tenantID); err != nil {
		return Transfer{}, err
	}
	if src.currency != dst.currency {
		return Transfer{}, fmt.Errorf("%w: %s -> %s", ErrCurrencyMismatch, src.currency, dst.currency)
	}
	if err := checkAccountActive(src); err != nil {
		return Transfer{}, err
	}
	if err := checkAccountActive(dst); err != nil {
		return Transfer{}, err
	}
	if err := checkDebitLimitsTx(ctx, tx, src.accountID, amount); err != nil {
		return Transfer{}, err
	}
	if err := checkCreditLimitsTx(ctx, tx, dst.accountID, dst.ledgerAccountID, amount); err != nil {
		return Transfer{}, err
	}

	ref := generateReference("TRF")
	jrn, err := postJournalTx(ctx, tx, p, PostJournalRequest{
		Reference:         generateReference("JRN"),
		ExternalReference: ref,
		JournalType:       JournalTypeTransfer,
		Currency:          src.currency,
		Description:       description,
		IdempotencyKey:    "transfer:" + idempotencyKey,
		Metadata: map[string]any{
			"transferReference":   ref,
			"sourceWalletId":      src.walletID,
			"destinationWalletId": dst.walletID,
		},
		Entries: []JournalEntryInput{
			{LedgerAccountID: src.ledgerAccountID, Side: SideDebit, Amount: amount, Description: description},
			{LedgerAccountID: dst.ledgerAccountID, Side: SideCredit, Amount: amount, Description: description},
		},
	}, "", false)
	if err != nil {
		return Transfer{}, err
	}

	var tr Transfer
	err = tx.QueryRow(ctx, `
		INSERT INTO transactions.transfers
		    (reference, source_wallet_id, destination_wallet_id, amount, currency, journal_id, idempotency_key, status, description, initiated_by, tenant_id)
		VALUES
		    ($1, $2::uuid, $3::uuid, $4, $5, $6::uuid, $7, 'POSTED', $8, nullif($9,'')::uuid, nullif($10,'')::uuid)
		RETURNING id::text, reference, source_wallet_id::text, destination_wallet_id::text,
		          amount, trim(currency), journal_id::text, idempotency_key, status, description, created_at`,
		ref, src.walletID, dst.walletID, amount, src.currency, jrn.ID, idempotencyKey,
		description, p.UserID, src.tenantID).
		Scan(&tr.ID, &tr.Reference, &tr.SourceWalletID, &tr.DestinationWalletID,
			&tr.Amount, &tr.Currency, &tr.JournalID, &tr.IdempotencyKey, &tr.Status, &tr.Description, &tr.CreatedAt)
	if err != nil {
		return Transfer{}, mapPGError(err)
	}

	if err := writeOutbox(ctx, tx, "transfer", tr.ID, "transfer.posted", tr); err != nil {
		return Transfer{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, src.tenantID, "transfer.posted", "transfer", tr.ID, map[string]any{
		"reference":           tr.Reference,
		"sourceWalletId":      tr.SourceWalletID,
		"destinationWalletId": tr.DestinationWalletID,
		"amount":              tr.Amount,
		"currency":            tr.Currency,
		"journalId":           tr.JournalID,
	}); err != nil {
		return Transfer{}, err
	}

	if err := saveIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash, 201, tr, tr.ID); err != nil {
		return Transfer{}, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Transfer{}, mapPGError(err)
	}
	return tr, nil
}
