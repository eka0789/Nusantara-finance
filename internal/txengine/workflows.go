package txengine

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nusantara-finance/nusantara-finance/internal/money"
)

func loadTransactionForUpdate(ctx context.Context, tx pgx.Tx, txID string) (Transaction, error) {
	var t Transaction
	err := tx.QueryRow(ctx, `
		SELECT id::text, reference, idempotency_key, transaction_type, status,
		       source_account_id::text, destination_account_id::text,
		       source_wallet_id::text, destination_wallet_id::text,
		       amount, fee_amount, total_debit_amount, trim(currency),
		       coalesce(journal_id::text,''), coalesce(reversal_journal_id::text,''),
		       description, coalesce(failure_code,''), coalesce(failure_reason,''),
		       coalesce(initiated_by::text,''), coalesce(authorized_by::text,''),
		       coalesce(tenant_id::text,''), version, created_at, updated_at, completed_at
		FROM transactions.transactions
		WHERE id = $1::uuid
		FOR UPDATE`, txID).
		Scan(&t.ID, &t.Reference, &t.IdempotencyKey, &t.TransactionType, &t.Status,
			&t.SourceAccountID, &t.DestinationAccountID,
			&t.SourceWalletID, &t.DestinationWalletID,
			&t.Amount, &t.FeeAmount, &t.TotalDebitAmount, &t.Currency,
			&t.JournalID, &t.ReversalJournalID,
			&t.Description, &t.FailureCode, &t.FailureReason,
			&t.InitiatedBy, &t.AuthorizedBy, &t.TenantID,
			&t.Version, &t.CreatedAt, &t.UpdatedAt, &t.CompletedAt)
	if err != nil {
		return Transaction{}, mapPGError(err)
	}
	return t, nil
}

// AuthorizeTransaction approves a PENDING transaction (enforcing maker != checker),
// re-validates accounts, limits, and balances under row locks, posts the balanced
// double-entry journal, updates balance projections, and commits before reporting COMPLETED.
func (e *Engine) AuthorizeTransaction(ctx context.Context, p Principal, txID, idempotencyKey string) (Transaction, error) {
	if !isValidUUID(txID) {
		return Transaction{}, ErrInvalidInput
	}
	if err := e.requirePermission(ctx, p, "transaction.authorize", txID, "", p.TenantID); err != nil {
		return Transaction{}, err
	}

	reqHash, err := hashPayload(map[string]string{"action": "authorize", "txId": txID})
	if err != nil {
		return Transaction{}, err
	}

	tx, err := e.db.Begin(ctx)
	if err != nil {
		return Transaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	const idemScope = "txengine.authorize"
	if idempotencyKey != "" {
		if err := lockIdempotencyScope(ctx, tx, idemScope, idempotencyKey); err != nil {
			return Transaction{}, err
		}
		if cached, found, err := checkIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash); err != nil {
			return Transaction{}, err
		} else if found {
			var prev Transaction
			if err := json.Unmarshal(cached, &prev); err != nil {
				return Transaction{}, err
			}
			return prev, nil
		}
	}

	out, err := loadTransactionForUpdate(ctx, tx, txID)
	if err != nil {
		return Transaction{}, err
	}
	if p.TenantID != "" && out.TenantID != "" && p.TenantID != out.TenantID {
		return Transaction{}, ErrForbidden
	}
	if out.Status != StatusPending {
		return Transaction{}, fmt.Errorf("%w: cannot authorize transaction in status %s", ErrInvalidTransition, out.Status)
	}
	if out.InitiatedBy != "" && out.InitiatedBy == p.UserID {
		return Transaction{}, ErrMakerCheckerConflict
	}

	locked, err := lockWalletsForTransfer(ctx, tx, []string{out.SourceWalletID, out.DestinationWalletID})
	if err != nil {
		return Transaction{}, err
	}
	src := locked[out.SourceWalletID]
	dst := locked[out.DestinationWalletID]

	if err := checkWalletActive(src); err != nil {
		return Transaction{}, err
	}
	if err := checkWalletActive(dst); err != nil {
		return Transaction{}, err
	}
	if err := checkDebitLimitsTx(ctx, tx, src.accountID, out.TotalDebitAmount); err != nil {
		return Transaction{}, err
	}
	if err := checkCreditLimitsTx(ctx, tx, dst.accountID, dst.ledgerAccountID, out.Amount); err != nil {
		return Transaction{}, err
	}

	journalKey := "txengine:auth:" + out.ID
	if err := e.executePostingAndCompleteTx(ctx, tx, p, &out, src, dst, journalKey); err != nil {
		return Transaction{}, err
	}

	if idempotencyKey != "" {
		if err := saveIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash, 200, out, out.ID); err != nil {
			return Transaction{}, mapPGError(err)
		}
	}

	// Do not report COMPLETED until PostgreSQL COMMIT succeeds.
	if err := tx.Commit(ctx); err != nil {
		return Transaction{}, mapPGError(err)
	}
	return out, nil
}

// CancelTransaction cancels a CREATED, VALIDATING, or PENDING transaction.
func (e *Engine) CancelTransaction(ctx context.Context, p Principal, txID, reason string) (Transaction, error) {
	reason = strings.TrimSpace(reason)
	if !isValidUUID(txID) || reason == "" {
		return Transaction{}, ErrInvalidInput
	}

	tx, err := e.db.Begin(ctx)
	if err != nil {
		return Transaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	out, err := loadTransactionForUpdate(ctx, tx, txID)
	if err != nil {
		return Transaction{}, err
	}
	if p.TenantID != "" && out.TenantID != "" && p.TenantID != out.TenantID {
		return Transaction{}, ErrForbidden
	}
	if err := e.canAccessOwner(ctx, p, "transaction.cancel", out.ID, out.InitiatedBy, out.TenantID); err != nil {
		return Transaction{}, err
	}
	if !CanTransition(out.Status, StatusCancelled) {
		return Transaction{}, fmt.Errorf("%w: cannot cancel transaction in status %s", ErrInvalidTransition, out.Status)
	}

	if err := transitionStatusTx(ctx, tx, &out, StatusCancelled, p.UserID, reason, nil); err != nil {
		return Transaction{}, err
	}
	if err := writeOutbox(ctx, tx, "transaction", out.ID, "transaction.cancelled", map[string]any{
		"transactionId": out.ID,
		"reference":     out.Reference,
		"reason":        reason,
	}); err != nil {
		return Transaction{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, out.TenantID, "transaction.cancelled", "transaction", out.ID, map[string]any{
		"reason": reason,
	}); err != nil {
		return Transaction{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Transaction{}, mapPGError(err)
	}
	return out, nil
}

// MarkUnknown transitions a PENDING or PROCESSING transaction to UNKNOWN when
// downstream state is ambiguous (e.g., timeout) so reconciliation can resolve it.
func (e *Engine) MarkUnknown(ctx context.Context, p Principal, txID, reason string) (Transaction, error) {
	reason = strings.TrimSpace(reason)
	if !isValidUUID(txID) || reason == "" {
		return Transaction{}, ErrInvalidInput
	}
	if err := e.requirePermission(ctx, p, "transaction.authorize", txID, "", p.TenantID); err != nil {
		return Transaction{}, err
	}

	tx, err := e.db.Begin(ctx)
	if err != nil {
		return Transaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	out, err := loadTransactionForUpdate(ctx, tx, txID)
	if err != nil {
		return Transaction{}, err
	}
	if p.TenantID != "" && out.TenantID != "" && p.TenantID != out.TenantID {
		return Transaction{}, ErrForbidden
	}
	if !CanTransition(out.Status, StatusUnknown) {
		return Transaction{}, fmt.Errorf("%w: %s -> UNKNOWN", ErrInvalidTransition, out.Status)
	}
	if err := transitionStatusTx(ctx, tx, &out, StatusUnknown, p.UserID, reason, nil); err != nil {
		return Transaction{}, err
	}
	if err := writeOutbox(ctx, tx, "transaction", out.ID, "transaction.unknown", map[string]any{
		"transactionId": out.ID,
		"reference":     out.Reference,
		"reason":        reason,
	}); err != nil {
		return Transaction{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, out.TenantID, "transaction.unknown", "transaction", out.ID, map[string]any{
		"reason": reason,
	}); err != nil {
		return Transaction{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Transaction{}, mapPGError(err)
	}
	return out, nil
}

// ResolveUnknownFailed resolves an UNKNOWN transaction to FAILED (when no ledger
// posting occurred) with explicit failure reason, outbox event, and audit trail.
func (e *Engine) ResolveUnknownFailed(ctx context.Context, p Principal, txID, failureCode, reason string) (Transaction, error) {
	reason = strings.TrimSpace(reason)
	failureCode = strings.TrimSpace(failureCode)
	if !isValidUUID(txID) || reason == "" || failureCode == "" {
		return Transaction{}, ErrInvalidInput
	}
	if err := e.requirePermission(ctx, p, "transaction.authorize", txID, "", p.TenantID); err != nil {
		return Transaction{}, err
	}

	tx, err := e.db.Begin(ctx)
	if err != nil {
		return Transaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	out, err := loadTransactionForUpdate(ctx, tx, txID)
	if err != nil {
		return Transaction{}, err
	}
	if p.TenantID != "" && out.TenantID != "" && p.TenantID != out.TenantID {
		return Transaction{}, ErrForbidden
	}
	if out.Status != StatusUnknown || out.JournalID != "" {
		return Transaction{}, fmt.Errorf("%w: cannot mark as FAILED", ErrInvalidTransition)
	}

	err = tx.QueryRow(ctx, `
		UPDATE transactions.transactions
		SET status = 'FAILED', failure_code = $2, failure_reason = $3,
		    version = version + 1, updated_at = now()
		WHERE id = $1::uuid
		RETURNING version, updated_at`, out.ID, failureCode, reason).Scan(&out.Version, &out.UpdatedAt)
	if err != nil {
		return Transaction{}, mapPGError(err)
	}
	out.Status = StatusFailed
	out.FailureCode = failureCode
	out.FailureReason = reason

	if err := appendStateHistory(ctx, tx, out.ID, StatusUnknown, StatusFailed, p.UserID, reason, map[string]any{"failureCode": failureCode}); err != nil {
		return Transaction{}, err
	}
	if err := writeOutbox(ctx, tx, "transaction", out.ID, "transaction.failed", out); err != nil {
		return Transaction{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, out.TenantID, "transaction.failed", "transaction", out.ID, map[string]any{
		"failureCode": failureCode,
		"reason":      reason,
	}); err != nil {
		return Transaction{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Transaction{}, mapPGError(err)
	}
	return out, nil
}

// ReverseTransaction reverses a COMPLETED transaction by atomically posting an
// offsetting REVERSAL journal (inverting principal and fee entries), linking
// ledger.journal_reversals, updating balance projections, and transitioning
// COMPLETED -> REVERSED.
func (e *Engine) ReverseTransaction(ctx context.Context, p Principal, txID, reason, idempotencyKey string) (result Transaction, fnErr error) {
	start := time.Now()
	defer func() { e.metrics.ObserveLedgerPost(time.Since(start), fnErr) }()
	reason = strings.TrimSpace(reason)
	if !isValidUUID(txID) || reason == "" {
		return Transaction{}, ErrInvalidInput
	}
	if err := e.requirePermission(ctx, p, "transaction.reverse", txID, "", p.TenantID); err != nil {
		return Transaction{}, err
	}

	reqHash, err := hashPayload(map[string]string{"action": "reverse", "txId": txID, "reason": reason})
	if err != nil {
		return Transaction{}, err
	}

	tx, err := e.db.Begin(ctx)
	if err != nil {
		return Transaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	const idemScope = "txengine.reverse"
	if idempotencyKey != "" {
		if err := lockIdempotencyScope(ctx, tx, idemScope, idempotencyKey); err != nil {
			return Transaction{}, err
		}
		if cached, found, err := checkIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash); err != nil {
			return Transaction{}, err
		} else if found {
			var prev Transaction
			if err := json.Unmarshal(cached, &prev); err != nil {
				return Transaction{}, err
			}
			return prev, nil
		}
	}

	out, err := loadTransactionForUpdate(ctx, tx, txID)
	if err != nil {
		return Transaction{}, err
	}
	if p.TenantID != "" && out.TenantID != "" && p.TenantID != out.TenantID {
		return Transaction{}, ErrForbidden
	}
	if out.Status == StatusReversed || out.ReversalJournalID != "" {
		return Transaction{}, ErrAlreadyReversed
	}
	if out.Status != StatusCompleted || out.JournalID == "" {
		return Transaction{}, fmt.Errorf("%w: only COMPLETED transactions can be reversed (current: %s)", ErrInvalidTransition, out.Status)
	}

	// Lock original journal header & verify not already reversed in ledger.journal_reversals.
	var origRef string
	if err := tx.QueryRow(ctx, `SELECT reference FROM ledger.journal_transactions WHERE id = $1::uuid FOR UPDATE`, out.JournalID).Scan(&origRef); err != nil {
		return Transaction{}, mapPGError(err)
	}
	var already bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ledger.journal_reversals WHERE original_journal_id = $1::uuid)`, out.JournalID).Scan(&already); err != nil {
		return Transaction{}, err
	}
	if already {
		return Transaction{}, ErrAlreadyReversed
	}

	// Load original journal entries to build exact inverted legs (including fee legs).
	eRows, err := tx.Query(ctx, `
		SELECT ledger_account_id::text, side, amount, description
		FROM ledger.journal_entries
		WHERE journal_id = $1::uuid
		ORDER BY entry_index ASC`, out.JournalID)
	if err != nil {
		return Transaction{}, err
	}
	type revLeg struct {
		ledgerAccountID string
		side            string
		amount          int64
		description     string
	}
	var legs []revLeg
	unique := make(map[string]struct{})
	for eRows.Next() {
		var l revLeg
		if err := eRows.Scan(&l.ledgerAccountID, &l.side, &l.amount, &l.description); err != nil {
			eRows.Close()
			return Transaction{}, err
		}
		if l.side == "DEBIT" {
			l.side = "CREDIT"
		} else {
			l.side = "DEBIT"
		}
		l.description = "Reversal: " + l.description
		legs = append(legs, l)
		unique[l.ledgerAccountID] = struct{}{}
	}
	eRows.Close()
	if err := eRows.Err(); err != nil {
		return Transaction{}, err
	}

	sortedIDs := make([]string, 0, len(unique))
	for id := range unique {
		sortedIDs = append(sortedIDs, id)
	}
	sort.Strings(sortedIDs)

	type lockedProj struct {
		id               string
		currency         string
		status           string
		normalBalance    string
		allowNegative    bool
		postedBalance    int64
		availableBalance int64
	}
	pRows, err := tx.Query(ctx, `
		SELECT bp.ledger_account_id::text, trim(bp.currency), la.status, bp.normal_balance, bp.allow_negative,
		       bp.posted_balance, bp.available_balance
		FROM ledger.balance_projections bp
		JOIN ledger.ledger_accounts la ON la.id = bp.ledger_account_id
		WHERE bp.ledger_account_id = ANY($1::uuid[])
		ORDER BY bp.ledger_account_id ASC
		FOR UPDATE OF bp`, sortedIDs)
	if err != nil {
		return Transaction{}, mapPGError(err)
	}
	projs := make(map[string]*lockedProj, len(sortedIDs))
	for pRows.Next() {
		var lp lockedProj
		if err := pRows.Scan(&lp.id, &lp.currency, &lp.status, &lp.normalBalance, &lp.allowNegative, &lp.postedBalance, &lp.availableBalance); err != nil {
			pRows.Close()
			return Transaction{}, err
		}
		projs[lp.id] = &lp
	}
	pRows.Close()
	if err := pRows.Err(); err != nil {
		return Transaction{}, err
	}
	if len(projs) != len(sortedIDs) {
		return Transaction{}, ErrNotFound
	}
	for _, id := range sortedIDs {
		lp := projs[id]
		if lp.currency != out.Currency {
			return Transaction{}, ErrCurrencyMismatch
		}
		// Reversals may return funds to a frozen wallet, but never to a closed one.
		if lp.status != "ACTIVE" && lp.status != "FROZEN" {
			return Transaction{}, ErrAccountClosed
		}
	}

	runningPosted := make(map[string]int64, len(sortedIDs))
	runningAvail := make(map[string]int64, len(sortedIDs))
	for _, id := range sortedIDs {
		runningPosted[id] = projs[id].postedBalance
		runningAvail[id] = projs[id].availableBalance
	}

	balancesAfter := make([]int64, len(legs))
	for i, l := range legs {
		lp := projs[l.ledgerAccountID]
		delta := l.amount
		if l.side != lp.normalBalance {
			delta = -l.amount
		}
		nextP, err := money.SafeAdd(runningPosted[lp.id], delta)
		if err != nil {
			return Transaction{}, err
		}
		nextA, err := money.SafeAdd(runningAvail[lp.id], delta)
		if err != nil {
			return Transaction{}, err
		}
		runningPosted[lp.id] = nextP
		runningAvail[lp.id] = nextA
		balancesAfter[i] = nextP
	}
	for _, id := range sortedIDs {
		if !projs[id].allowNegative && (runningPosted[id] < 0 || runningAvail[id] < 0) {
			return Transaction{}, ErrInsufficientFunds
		}
	}

	revRef := generateReference("REV")
	var revJournalID string
	var postedAt time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger.journal_transactions
		    (reference, external_reference, journal_type, currency, status, description, idempotency_key, reversal_of_id, posted_by, tenant_id)
		VALUES
		    ($1, $2, 'REVERSAL', $3, 'POSTED', $4, nullif($5,''), $6::uuid, nullif($7,'')::uuid, nullif($8,'')::uuid)
		RETURNING id::text, posted_at`,
		revRef, out.Reference, out.Currency, fmt.Sprintf("Reversal of %s: %s", origRef, reason),
		idempotencyKey, out.JournalID, p.UserID, out.TenantID).Scan(&revJournalID, &postedAt)
	if err != nil {
		return Transaction{}, mapPGError(err)
	}

	for i, l := range legs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger.journal_entries
			    (journal_id, entry_index, ledger_account_id, side, amount, currency, balance_after, description, posted_at)
			VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8, $9)`,
			revJournalID, int16(i), l.ledgerAccountID, l.side, l.amount, out.Currency, balancesAfter[i], l.description, postedAt); err != nil {
			return Transaction{}, mapPGError(err)
		}
	}

	for _, id := range sortedIDs {
		if _, err := tx.Exec(ctx, `
			UPDATE ledger.balance_projections
			SET posted_balance = $2, available_balance = $3, version = version + 1,
			    last_journal_id = $4::uuid, updated_at = now()
			WHERE ledger_account_id = $1::uuid`,
			id, runningPosted[id], runningAvail[id], revJournalID); err != nil {
			return Transaction{}, mapPGError(err)
		}
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger.journal_reversals (original_journal_id, reversal_journal_id, reason, reversed_by)
		VALUES ($1::uuid, $2::uuid, $3, nullif($4,'')::uuid)`,
		out.JournalID, revJournalID, reason, p.UserID); err != nil {
		return Transaction{}, mapPGError(err)
	}

	err = tx.QueryRow(ctx, `
		UPDATE transactions.transactions
		SET status = 'REVERSED', reversal_journal_id = $2::uuid,
		    version = version + 1, updated_at = now()
		WHERE id = $1::uuid
		RETURNING version, updated_at`, out.ID, revJournalID).Scan(&out.Version, &out.UpdatedAt)
	if err != nil {
		return Transaction{}, mapPGError(err)
	}
	out.Status = StatusReversed
	out.ReversalJournalID = revJournalID

	if err := appendStateHistory(ctx, tx, out.ID, StatusCompleted, StatusReversed, p.UserID, reason, map[string]any{"reversalJournalId": revJournalID}); err != nil {
		return Transaction{}, err
	}
	if err := writeOutbox(ctx, tx, "journal", revJournalID, "ledger.journal.reversed", map[string]any{
		"originalJournalId": out.JournalID,
		"reversalJournalId": revJournalID,
		"transactionId":     out.ID,
		"reason":            reason,
	}); err != nil {
		return Transaction{}, err
	}
	if err := writeOutbox(ctx, tx, "transaction", out.ID, "transaction.reversed", out); err != nil {
		return Transaction{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, out.TenantID, "ledger.journal.reversed", "journal", revJournalID, map[string]any{
		"originalJournalId": out.JournalID,
		"transactionId":     out.ID,
	}); err != nil {
		return Transaction{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, out.TenantID, "transaction.reversed", "transaction", out.ID, map[string]any{
		"reversalJournalId": revJournalID,
		"reason":            reason,
	}); err != nil {
		return Transaction{}, err
	}

	if idempotencyKey != "" {
		if err := saveIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash, 200, out, out.ID); err != nil {
			return Transaction{}, mapPGError(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Transaction{}, mapPGError(err)
	}
	return out, nil
}
