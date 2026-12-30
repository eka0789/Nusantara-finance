package txengine

import (
	"context"
	"strings"
	"time"
)

// GetTransaction returns a transaction together with its complete append-only
// state transition history.
func (e *Engine) GetTransaction(ctx context.Context, p Principal, txID string) (Transaction, error) {
	if !isValidUUID(txID) {
		return Transaction{}, ErrInvalidInput
	}
	var t Transaction
	var srcOwner, dstOwner string
	err := e.db.QueryRow(ctx, `
		SELECT t.id::text, t.reference, t.idempotency_key, t.transaction_type, t.status,
		       t.source_account_id::text, t.destination_account_id::text,
		       t.source_wallet_id::text, t.destination_wallet_id::text,
		       t.amount, t.fee_amount, t.total_debit_amount, trim(t.currency),
		       coalesce(t.journal_id::text,''), coalesce(t.reversal_journal_id::text,''),
		       t.description, coalesce(t.failure_code,''), coalesce(t.failure_reason,''),
		       coalesce(t.initiated_by::text,''), coalesce(t.authorized_by::text,''),
		       coalesce(t.tenant_id::text,''), t.version, t.created_at, t.updated_at, t.completed_at,
		       sw.owner_user_id::text, dw.owner_user_id::text
		FROM transactions.transactions t
		JOIN accounts.wallets sw ON sw.id = t.source_wallet_id
		JOIN accounts.wallets dw ON dw.id = t.destination_wallet_id
		WHERE t.id = $1::uuid`, txID).
		Scan(&t.ID, &t.Reference, &t.IdempotencyKey, &t.TransactionType, &t.Status,
			&t.SourceAccountID, &t.DestinationAccountID,
			&t.SourceWalletID, &t.DestinationWalletID,
			&t.Amount, &t.FeeAmount, &t.TotalDebitAmount, &t.Currency,
			&t.JournalID, &t.ReversalJournalID,
			&t.Description, &t.FailureCode, &t.FailureReason,
			&t.InitiatedBy, &t.AuthorizedBy, &t.TenantID,
			&t.Version, &t.CreatedAt, &t.UpdatedAt, &t.CompletedAt,
			&srcOwner, &dstOwner)
	if err != nil {
		return Transaction{}, mapPGError(err)
	}

	ownerForCheck := srcOwner
	if p.UserID == dstOwner {
		ownerForCheck = dstOwner
	}
	if err := e.canAccessOwner(ctx, p, "transaction.read", t.ID, ownerForCheck, t.TenantID); err != nil {
		return Transaction{}, err
	}

	rows, err := e.db.Query(ctx, `
		SELECT id, transaction_id::text, coalesce(from_status,''), to_status,
		       coalesce(actor_user_id::text,''), reason, metadata, created_at
		FROM transactions.transaction_state_history
		WHERE transaction_id = $1::uuid
		ORDER BY id ASC`, t.ID)
	if err != nil {
		return Transaction{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var h StateTransition
		if err := rows.Scan(&h.ID, &h.TransactionID, &h.FromStatus, &h.ToStatus,
			&h.ActorUserID, &h.Reason, &h.Metadata, &h.CreatedAt); err != nil {
			return Transaction{}, err
		}
		t.StateHistory = append(t.StateHistory, h)
	}
	return t, rows.Err()
}

// ListTransactions returns filtered transaction history visible to the caller.
func (e *Engine) ListTransactions(ctx context.Context, p Principal, f HistoryFilter) ([]Transaction, error) {
	if err := e.requirePermission(ctx, p, "transaction.read", "", p.UserID, p.TenantID); err != nil {
		return nil, err
	}
	if f.WalletID != "" && !isValidUUID(f.WalletID) {
		return nil, ErrInvalidInput
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	rows, err := e.db.Query(ctx, `
		SELECT t.id::text, t.reference, t.idempotency_key, t.transaction_type, t.status,
		       t.source_account_id::text, t.destination_account_id::text,
		       t.source_wallet_id::text, t.destination_wallet_id::text,
		       t.amount, t.fee_amount, t.total_debit_amount, trim(t.currency),
		       coalesce(t.journal_id::text,''), coalesce(t.reversal_journal_id::text,''),
		       t.description, coalesce(t.failure_code,''), coalesce(t.failure_reason,''),
		       coalesce(t.initiated_by::text,''), coalesce(t.authorized_by::text,''),
		       coalesce(t.tenant_id::text,''), t.version, t.created_at, t.updated_at, t.completed_at
		FROM transactions.transactions t
		JOIN accounts.wallets sw ON sw.id = t.source_wallet_id
		JOIN accounts.wallets dw ON dw.id = t.destination_wallet_id
		WHERE (sw.owner_user_id = $1::uuid OR dw.owner_user_id = $1::uuid)
		  AND ($2 = '' OR t.status = $2)
		  AND ($3 = '' OR t.transaction_type = $3)
		  AND ($4 = '' OR t.source_wallet_id = nullif($4,'')::uuid OR t.destination_wallet_id = nullif($4,'')::uuid)
		  AND ($5::timestamptz IS NULL OR t.created_at >= $5)
		  AND ($6::timestamptz IS NULL OR t.created_at <= $6)
		ORDER BY t.created_at DESC
		LIMIT $7 OFFSET $8`,
		p.UserID, strings.ToUpper(strings.TrimSpace(f.Status)), strings.ToUpper(strings.TrimSpace(f.Type)),
		strings.TrimSpace(f.WalletID), f.From, f.To, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Transaction, 0)
	for rows.Next() {
		var t Transaction
		if err := rows.Scan(&t.ID, &t.Reference, &t.IdempotencyKey, &t.TransactionType, &t.Status,
			&t.SourceAccountID, &t.DestinationAccountID,
			&t.SourceWalletID, &t.DestinationWalletID,
			&t.Amount, &t.FeeAmount, &t.TotalDebitAmount, &t.Currency,
			&t.JournalID, &t.ReversalJournalID,
			&t.Description, &t.FailureCode, &t.FailureReason,
			&t.InitiatedBy, &t.AuthorizedBy, &t.TenantID,
			&t.Version, &t.CreatedAt, &t.UpdatedAt, &t.CompletedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetTransactionStatement builds a wallet-scoped transaction statement over
// [from, to] with ledger-derived opening/closing balances and fee breakdown.
func (e *Engine) GetTransactionStatement(ctx context.Context, p Principal, walletID string, from, to time.Time) (TransactionStatement, error) {
	if !isValidUUID(walletID) || !to.After(from) {
		return TransactionStatement{}, ErrInvalidInput
	}
	var accountID, ownerID, tenantID, ledgerAccountID, currency, normalBalance string
	err := e.db.QueryRow(ctx, `
		SELECT w.account_id::text, w.owner_user_id::text, coalesce(w.tenant_id::text,''),
		       w.ledger_account_id::text, trim(w.currency), la.normal_balance
		FROM accounts.wallets w
		JOIN ledger.ledger_accounts la ON la.id = w.ledger_account_id
		WHERE w.id = $1::uuid`, walletID).
		Scan(&accountID, &ownerID, &tenantID, &ledgerAccountID, &currency, &normalBalance)
	if err != nil {
		return TransactionStatement{}, mapPGError(err)
	}
	if err := e.canAccessOwner(ctx, p, "transaction.read", walletID, ownerID, tenantID); err != nil {
		return TransactionStatement{}, err
	}

	stmt := TransactionStatement{
		WalletID:    walletID,
		AccountID:   accountID,
		Currency:    currency,
		From:        from.UTC(),
		To:          to.UTC(),
		Items:       make([]TransactionStatementItem, 0),
		GeneratedAt: time.Now().UTC(),
	}

	// Opening balance prior to `from` from immutable ledger entries.
	if err := e.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE WHEN side = $2 THEN amount ELSE -amount END), 0)
		FROM ledger.journal_entries
		WHERE ledger_account_id = $1::uuid AND posted_at < $3`,
		ledgerAccountID, normalBalance, from.UTC()).Scan(&stmt.OpeningBalance); err != nil {
		return TransactionStatement{}, err
	}

	// Closing balance at `to` from immutable ledger entries.
	if err := e.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE WHEN side = $2 THEN amount ELSE -amount END), 0)
		FROM ledger.journal_entries
		WHERE ledger_account_id = $1::uuid AND posted_at <= $3`,
		ledgerAccountID, normalBalance, to.UTC()).Scan(&stmt.ClosingBalance); err != nil {
		return TransactionStatement{}, err
	}

	rows, err := e.db.Query(ctx, `
		SELECT id::text, reference, transaction_type, status,
		       source_wallet_id::text, destination_wallet_id::text,
		       amount, fee_amount, total_debit_amount,
		       coalesce(journal_id::text,''), description, coalesce(completed_at, created_at)
		FROM transactions.transactions
		WHERE (source_wallet_id = $1::uuid OR destination_wallet_id = $1::uuid)
		  AND status IN ('COMPLETED', 'REVERSED')
		  AND coalesce(completed_at, created_at) >= $2
		  AND coalesce(completed_at, created_at) <= $3
		ORDER BY coalesce(completed_at, created_at) ASC, id ASC`,
		walletID, from.UTC(), to.UTC())
	if err != nil {
		return TransactionStatement{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var item TransactionStatementItem
		var srcID, dstID string
		var totalDebit int64
		if err := rows.Scan(&item.TransactionID, &item.Reference, &item.TransactionType, &item.Status,
			&srcID, &dstID, &item.Amount, &item.FeeAmount, &totalDebit,
			&item.JournalID, &item.Description, &item.EffectiveAt); err != nil {
			return TransactionStatement{}, err
		}
		if srcID == walletID {
			item.Direction = "DEBIT"
			item.CounterpartyID = dstID
			item.NetImpact = -totalDebit
			stmt.TotalDebits += totalDebit
			stmt.TotalFees += item.FeeAmount
		} else {
			item.Direction = "CREDIT"
			item.CounterpartyID = srcID
			item.NetImpact = item.Amount
			stmt.TotalCredits += item.Amount
		}
		stmt.Items = append(stmt.Items, item)
	}
	return stmt, rows.Err()
}

// ListFeeSchedules returns all active transfer fee schedules.
func (e *Engine) ListFeeSchedules(ctx context.Context, p Principal) ([]FeeSchedule, error) {
	if err := e.requirePermission(ctx, p, "transaction.read", "", p.UserID, p.TenantID); err != nil {
		return nil, err
	}
	rows, err := e.db.Query(ctx, `
		SELECT id::text, transaction_type, trim(currency), fee_mode, fixed_fee, bps, min_fee, max_fee, active, updated_at
		FROM transactions.fee_schedules
		WHERE active = true
		ORDER BY currency ASC, transaction_type ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]FeeSchedule, 0)
	for rows.Next() {
		var fs FeeSchedule
		if err := rows.Scan(&fs.ID, &fs.TransactionType, &fs.Currency, &fs.FeeMode, &fs.FixedFee, &fs.BPS, &fs.MinFee, &fs.MaxFee, &fs.Active, &fs.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, fs)
	}
	return out, rows.Err()
}
