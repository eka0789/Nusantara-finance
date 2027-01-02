package txengine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/money"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/metrics"
)

// Engine coordinates Phase 5 transaction lifecycle, internal transfers with
// fees, pending authorization, reversals, statements, history, and outbox publishing.
type Engine struct {
	db      *pgxpool.Pool
	auth    Authorizer
	metrics *metrics.Metrics
}

// SetMetrics attaches Prometheus collectors. It is optional so tests can run
// the engine without observability.
func (e *Engine) SetMetrics(m *metrics.Metrics) { e.metrics = m }

func NewEngine(db *pgxpool.Pool, auth Authorizer) (*Engine, error) {
	if db == nil {
		return nil, errors.New("transaction engine database pool is required")
	}
	return &Engine{db: db, auth: auth}, nil
}

// CreateInternalTransfer executes the full internal transfer pipeline:
//  1. Validate idempotency & request payload.
//  2. Lock accounts -> wallets -> balance projections in deterministic UUID order.
//  3. Validate ownership, source/destination accounts & wallets, currency, fee,
//     available balance, account limits, and authorization.
//  4. Record explicit state transitions (CREATED -> VALIDATING -> PENDING or PROCESSING -> COMPLETED).
//  5. Post balanced double-entry ledger entries (2-leg or 3-leg with fee revenue),
//     update balance projections atomically, save audit & outbox events.
//  6. Commit PostgreSQL transaction FIRST; only return COMPLETED after commit succeeds.
func (e *Engine) CreateInternalTransfer(ctx context.Context, p Principal, req CreateTransferRequest) (Transaction, error) {
	if !isValidUUID(req.SourceWalletID) || !isValidUUID(req.DestinationWalletID) ||
		req.SourceWalletID == req.DestinationWalletID || req.Amount <= 0 ||
		strings.TrimSpace(req.IdempotencyKey) == "" {
		return Transaction{}, ErrInvalidInput
	}
	txType := strings.ToUpper(strings.TrimSpace(req.TransactionType))
	if txType == "" {
		txType = TypeInternalTransfer
	}
	switch txType {
	case TypeInternalTransfer, TypeInstantFeeTransfer, TypeMerchantTransfer:
	default:
		return Transaction{}, fmt.Errorf("%w: unsupported transactionType %q", ErrInvalidInput, txType)
	}
	desc := strings.TrimSpace(req.Description)
	if desc == "" {
		desc = "Internal transfer"
	}

	reqHash, err := hashPayload(map[string]any{
		"transactionType":      txType,
		"sourceWalletId":       req.SourceWalletID,
		"destinationWalletId":  req.DestinationWalletID,
		"amount":               req.Amount,
		"description":          desc,
		"requireAuthorization": req.RequireAuthorization,
	})
	if err != nil {
		return Transaction{}, err
	}

	tx, err := e.db.Begin(ctx)
	if err != nil {
		return Transaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	idemScope := "txengine.transfer:" + p.UserID
	if err := lockIdempotencyScope(ctx, tx, idemScope, req.IdempotencyKey); err != nil {
		return Transaction{}, err
	}
	if cached, found, err := checkIdempotency(ctx, tx, idemScope, req.IdempotencyKey, reqHash); err != nil {
		return Transaction{}, err
	} else if found {
		var prev Transaction
		if err := json.Unmarshal(cached, &prev); err != nil {
			return Transaction{}, err
		}
		return prev, nil
	}

	// Lock accounts -> wallets in deterministic UUID ascending order (deadlock-free).
	locked, err := lockWalletsForTransfer(ctx, tx, []string{req.SourceWalletID, req.DestinationWalletID})
	if err != nil {
		return Transaction{}, err
	}
	src := locked[req.SourceWalletID]
	dst := locked[req.DestinationWalletID]

	// Validate ownership and authorization to initiate.
	if err := e.canAccessOwner(ctx, p, "transaction.create", src.walletID, src.ownerUserID, src.tenantID); err != nil {
		return Transaction{}, err
	}
	// Validate currency & active state of both accounts and wallets.
	if src.currency != dst.currency {
		return Transaction{}, fmt.Errorf("%w: %s -> %s", ErrCurrencyMismatch, src.currency, dst.currency)
	}
	if err := checkWalletActive(src); err != nil {
		return Transaction{}, err
	}
	if err := checkWalletActive(dst); err != nil {
		return Transaction{}, err
	}

	// Resolve currency-specific transfer fee.
	feeSchedule, err := lookupFeeScheduleTx(ctx, tx, txType, src.currency)
	if err != nil {
		return Transaction{}, err
	}
	feeAmount, err := CalculateFee(req.Amount, feeSchedule)
	if err != nil {
		return Transaction{}, err
	}
	totalDebit, err := money.SafeAdd(req.Amount, feeAmount)
	if err != nil {
		return Transaction{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	// Validate source debit limits (on amount + fee) and destination credit/max-balance limits.
	if err := checkDebitLimitsTx(ctx, tx, src.accountID, totalDebit); err != nil {
		return Transaction{}, err
	}
	if err := checkCreditLimitsTx(ctx, tx, dst.accountID, dst.ledgerAccountID, req.Amount); err != nil {
		return Transaction{}, err
	}

	// Create transaction in CREATED state and record state history.
	metaRaw, err := json.Marshal(nonNilMap(req.Metadata))
	if err != nil {
		return Transaction{}, err
	}
	ref := generateReference("TXN")
	var out Transaction
	err = tx.QueryRow(ctx, `
		INSERT INTO transactions.transactions
		    (reference, idempotency_key, transaction_type, status,
		     source_account_id, destination_account_id, source_wallet_id, destination_wallet_id,
		     amount, fee_amount, total_debit_amount, currency, description,
		     initiated_by, tenant_id, metadata)
		VALUES
		    ($1, $2, $3, 'CREATED',
		     $4::uuid, $5::uuid, $6::uuid, $7::uuid,
		     $8, $9, $10, $11, $12,
		     nullif($13,'')::uuid, nullif($14,'')::uuid, $15::jsonb)
		RETURNING id::text, reference, idempotency_key, transaction_type, status,
		          source_account_id::text, destination_account_id::text,
		          source_wallet_id::text, destination_wallet_id::text,
		          amount, fee_amount, total_debit_amount, trim(currency),
		          description, coalesce(initiated_by::text,''), coalesce(tenant_id::text,''),
		          version, created_at, updated_at`,
		ref, req.IdempotencyKey, txType,
		src.accountID, dst.accountID, src.walletID, dst.walletID,
		req.Amount, feeAmount, totalDebit, src.currency, desc,
		p.UserID, src.tenantID, string(metaRaw)).
		Scan(&out.ID, &out.Reference, &out.IdempotencyKey, &out.TransactionType, &out.Status,
			&out.SourceAccountID, &out.DestinationAccountID,
			&out.SourceWalletID, &out.DestinationWalletID,
			&out.Amount, &out.FeeAmount, &out.TotalDebitAmount, &out.Currency,
			&out.Description, &out.InitiatedBy, &out.TenantID,
			&out.Version, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return Transaction{}, mapPGError(err)
	}
	if err := appendStateHistory(ctx, tx, out.ID, "", StatusCreated, p.UserID, "transaction created", nil); err != nil {
		return Transaction{}, err
	}

	// Transition CREATED -> VALIDATING.
	if err := transitionStatusTx(ctx, tx, &out, StatusValidating, p.UserID, "validating accounts, limits, and balance", nil); err != nil {
		return Transaction{}, err
	}

	// If explicit authorization is requested, park in PENDING without debiting the ledger yet.
	if req.RequireAuthorization {
		// Verify current balance is sufficient before parking in PENDING.
		var avail int64
		if err := tx.QueryRow(ctx, `SELECT available_balance FROM ledger.balance_projections WHERE ledger_account_id = $1::uuid`, src.ledgerAccountID).Scan(&avail); err != nil {
			return Transaction{}, mapPGError(err)
		}
		if avail < totalDebit {
			return Transaction{}, ErrInsufficientFunds
		}
		if err := transitionStatusTx(ctx, tx, &out, StatusPending, p.UserID, "awaiting transaction authorization", nil); err != nil {
			return Transaction{}, err
		}
		if err := writeOutbox(ctx, tx, "transaction", out.ID, "transaction.pending", out); err != nil {
			return Transaction{}, err
		}
		if err := writeAudit(ctx, tx, p.UserID, src.tenantID, "transaction.pending", "transaction", out.ID, map[string]any{
			"reference":   out.Reference,
			"amount":      out.Amount,
			"feeAmount":   out.FeeAmount,
			"currency":    out.Currency,
			"source":      out.SourceWalletID,
			"destination": out.DestinationWalletID,
		}); err != nil {
			return Transaction{}, err
		}
		if err := saveIdempotency(ctx, tx, idemScope, req.IdempotencyKey, reqHash, 202, out, out.ID); err != nil {
			return Transaction{}, mapPGError(err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Transaction{}, mapPGError(err)
		}
		return out, nil
	}

	// Transition VALIDATING -> PROCESSING -> post double-entry ledger -> COMPLETED.
	if err := e.executePostingAndCompleteTx(ctx, tx, p, &out, src, dst, "txengine:"+req.IdempotencyKey); err != nil {
		return Transaction{}, err
	}

	if err := saveIdempotency(ctx, tx, idemScope, req.IdempotencyKey, reqHash, 201, out, out.ID); err != nil {
		return Transaction{}, mapPGError(err)
	}

	// CRITICAL INVARIANT: Do not report COMPLETED until PostgreSQL COMMIT succeeds.
	if err := tx.Commit(ctx); err != nil {
		return Transaction{}, mapPGError(err)
	}
	return out, nil
}

// executePostingAndCompleteTx transitions a transaction to PROCESSING, posts
// the balanced double-entry journal (2-leg or 3-leg with fee), updates balance
// projections atomically under FOR UPDATE row locks, transitions to COMPLETED,
// and writes outbox + audit events. Caller must commit tx before reporting COMPLETED.
func (e *Engine) executePostingAndCompleteTx(ctx context.Context, tx pgx.Tx, p Principal, out *Transaction, src, dst lockedWallet, journalIdemKey string) (err error) {
	start := time.Now()
	defer func() { e.metrics.ObserveLedgerPost(time.Since(start), err) }()
	if err := transitionStatusTx(ctx, tx, out, StatusProcessing, p.UserID, "posting double-entry ledger journal", nil); err != nil {
		return err
	}

	type leg struct {
		ledgerAccountID string
		side            string
		amount          int64
		description     string
	}
	legs := []leg{
		{ledgerAccountID: src.ledgerAccountID, side: "DEBIT", amount: out.TotalDebitAmount, description: out.Description},
		{ledgerAccountID: dst.ledgerAccountID, side: "CREDIT", amount: out.Amount, description: out.Description},
	}
	if out.FeeAmount > 0 {
		feeLA, err := systemFeeAccountID(ctx, tx, out.Currency)
		if err != nil {
			return err
		}
		legs = append(legs, leg{
			ledgerAccountID: feeLA,
			side:            "CREDIT",
			amount:          out.FeeAmount,
			description:     fmt.Sprintf("Transfer fee (%s)", out.Reference),
		})
	}

	// Deduplicate and sort ledger account IDs ascending for deadlock-free row locking.
	unique := make(map[string]struct{}, len(legs))
	for _, l := range legs {
		unique[l.ledgerAccountID] = struct{}{}
	}
	sortedIDs := make([]string, 0, len(unique))
	for id := range unique {
		sortedIDs = append(sortedIDs, id)
	}
	sort.Strings(sortedIDs)

	type lockedProj struct {
		id               string
		currency         string
		normalBalance    string
		allowNegative    bool
		status           string
		postedBalance    int64
		availableBalance int64
	}
	rows, err := tx.Query(ctx, `
		SELECT bp.ledger_account_id::text, trim(bp.currency), bp.normal_balance, bp.allow_negative,
		       la.status, bp.posted_balance, bp.available_balance
		FROM ledger.balance_projections bp
		JOIN ledger.ledger_accounts la ON la.id = bp.ledger_account_id
		WHERE bp.ledger_account_id = ANY($1::uuid[])
		ORDER BY bp.ledger_account_id ASC
		FOR UPDATE`, sortedIDs)
	if err != nil {
		return mapPGError(err)
	}
	projs := make(map[string]*lockedProj, len(sortedIDs))
	for rows.Next() {
		var lp lockedProj
		if err := rows.Scan(&lp.id, &lp.currency, &lp.normalBalance, &lp.allowNegative,
			&lp.status, &lp.postedBalance, &lp.availableBalance); err != nil {
			rows.Close()
			return err
		}
		projs[lp.id] = &lp
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(projs) != len(sortedIDs) {
		return ErrNotFound
	}

	runningPosted := make(map[string]int64, len(sortedIDs))
	runningAvail := make(map[string]int64, len(sortedIDs))
	for _, id := range sortedIDs {
		lp := projs[id]
		if lp.currency != out.Currency {
			return ErrCurrencyMismatch
		}
		if lp.status == "FROZEN" {
			return ErrAccountFrozen
		}
		if lp.status != "ACTIVE" {
			return ErrAccountClosed
		}
		runningPosted[id] = lp.postedBalance
		runningAvail[id] = lp.availableBalance
	}

	entryBalancesAfter := make([]int64, len(legs))
	for i, l := range legs {
		lp := projs[l.ledgerAccountID]
		delta := l.amount
		if l.side != lp.normalBalance {
			delta = -l.amount
		}
		nextP, err := money.SafeAdd(runningPosted[lp.id], delta)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		nextA, err := money.SafeAdd(runningAvail[lp.id], delta)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		runningPosted[lp.id] = nextP
		runningAvail[lp.id] = nextA
		entryBalancesAfter[i] = nextP
	}

	for _, id := range sortedIDs {
		if !projs[id].allowNegative && (runningPosted[id] < 0 || runningAvail[id] < 0) {
			return ErrInsufficientFunds
		}
	}

	// Insert immutable journal header + entries.
	jrnRef := generateReference("JRN")
	metaBytes, _ := json.Marshal(map[string]any{
		"transactionId":        out.ID,
		"transactionReference": out.Reference,
		"transactionType":      out.TransactionType,
		"feeAmount":            out.FeeAmount,
	})
	var journalID string
	var postedAt time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger.journal_transactions
		    (reference, external_reference, journal_type, currency, status, description, idempotency_key, posted_by, tenant_id, metadata)
		VALUES
		    ($1, $2, 'TRANSFER', $3, 'POSTED', $4, $5, nullif($6,'')::uuid, nullif($7,'')::uuid, $8::jsonb)
		RETURNING id::text, posted_at`,
		jrnRef, out.Reference, out.Currency, out.Description, journalIdemKey, p.UserID, out.TenantID, string(metaBytes)).
		Scan(&journalID, &postedAt)
	if err != nil {
		return mapPGError(err)
	}

	for i, l := range legs {
		_, err = tx.Exec(ctx, `
			INSERT INTO ledger.journal_entries
			    (journal_id, entry_index, ledger_account_id, side, amount, currency, balance_after, description, posted_at)
			VALUES
			    ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8, $9)`,
			journalID, int16(i), l.ledgerAccountID, l.side, l.amount, out.Currency, entryBalancesAfter[i], l.description, postedAt)
		if err != nil {
			return mapPGError(err)
		}
	}

	for _, id := range sortedIDs {
		_, err = tx.Exec(ctx, `
			UPDATE ledger.balance_projections
			SET posted_balance = $2,
			    available_balance = $3,
			    version = version + 1,
			    last_journal_id = $4::uuid,
			    updated_at = now()
			WHERE ledger_account_id = $1::uuid`,
			id, runningPosted[id], runningAvail[id], journalID)
		if err != nil {
			return mapPGError(err)
		}
	}

	// Outbox & audit for the posted journal (maintains Phase 4 journal invariants).
	if err := writeOutbox(ctx, tx, "journal", journalID, "ledger.journal.posted", map[string]any{
		"journalId":     journalID,
		"reference":     jrnRef,
		"transactionId": out.ID,
		"currency":      out.Currency,
	}); err != nil {
		return err
	}
	if err := writeAudit(ctx, tx, p.UserID, out.TenantID, "ledger.journal.posted", "journal", journalID, map[string]any{
		"reference":     jrnRef,
		"transactionId": out.ID,
	}); err != nil {
		return err
	}

	// Transition PROCESSING -> COMPLETED with journal_id & completed_at.
	var completedAt time.Time
	err = tx.QueryRow(ctx, `
		UPDATE transactions.transactions
		SET status = 'COMPLETED',
		    journal_id = $2::uuid,
		    authorized_by = COALESCE(authorized_by, nullif($3,'')::uuid),
		    completed_at = now(),
		    version = version + 1,
		    updated_at = now()
		WHERE id = $1::uuid
		RETURNING version, updated_at, completed_at`,
		out.ID, journalID, p.UserID).Scan(&out.Version, &out.UpdatedAt, &completedAt)
	if err != nil {
		return mapPGError(err)
	}
	prevStatus := out.Status
	out.Status = StatusCompleted
	out.JournalID = journalID
	out.CompletedAt = &completedAt
	if out.AuthorizedBy == "" {
		out.AuthorizedBy = p.UserID
	}

	if err := appendStateHistory(ctx, tx, out.ID, prevStatus, StatusCompleted, p.UserID, "ledger journal posted", map[string]any{"journalId": journalID}); err != nil {
		return err
	}
	if err := writeOutbox(ctx, tx, "transaction", out.ID, "transaction.completed", out); err != nil {
		return err
	}
	if err := writeAudit(ctx, tx, p.UserID, out.TenantID, "transaction.completed", "transaction", out.ID, map[string]any{
		"reference":   out.Reference,
		"journalId":   journalID,
		"amount":      out.Amount,
		"feeAmount":   out.FeeAmount,
		"currency":    out.Currency,
		"source":      out.SourceWalletID,
		"destination": out.DestinationWalletID,
	}); err != nil {
		return err
	}
	return nil
}

// --- Shared transactional helpers ---

type lockedWallet struct {
	walletID        string
	accountID       string
	ownerUserID     string
	tenantID        string
	ledgerAccountID string
	currency        string
	walletStatus    string
	accountStatus   string
}

func lockWalletsForTransfer(ctx context.Context, tx pgx.Tx, walletIDs []string) (map[string]lockedWallet, error) {
	sorted := append([]string(nil), walletIDs...)
	sort.Strings(sorted)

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
	if _, err := tx.Exec(ctx, `SELECT id FROM accounts.accounts WHERE id = ANY($1::uuid[]) ORDER BY id ASC FOR UPDATE`, accountIDs); err != nil {
		return nil, mapPGError(err)
	}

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

	out := make(map[string]lockedWallet, len(sorted))
	for rows.Next() {
		var w lockedWallet
		if err := rows.Scan(&w.walletID, &w.accountID, &w.ownerUserID, &w.tenantID,
			&w.ledgerAccountID, &w.currency, &w.walletStatus, &w.accountStatus); err != nil {
			return nil, err
		}
		out[w.walletID] = w
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) != len(sorted) {
		return nil, ErrNotFound
	}
	return out, nil
}

func checkWalletActive(w lockedWallet) error {
	if w.accountStatus == "FROZEN" || w.walletStatus == "FROZEN" {
		return ErrAccountFrozen
	}
	if w.accountStatus != "ACTIVE" || w.walletStatus != "ACTIVE" {
		return ErrAccountClosed
	}
	return nil
}

func lookupFeeScheduleTx(ctx context.Context, tx pgx.Tx, txType, currency string) (FeeSchedule, error) {
	var fs FeeSchedule
	err := tx.QueryRow(ctx, `
		SELECT id::text, transaction_type, trim(currency), fee_mode, fixed_fee, bps, min_fee, max_fee, active, updated_at
		FROM transactions.fee_schedules
		WHERE transaction_type = $1 AND currency = $2 AND active = true`,
		txType, currency).
		Scan(&fs.ID, &fs.TransactionType, &fs.Currency, &fs.FeeMode, &fs.FixedFee, &fs.BPS, &fs.MinFee, &fs.MaxFee, &fs.Active, &fs.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		// Zero-fee default for currencies without an explicit schedule row.
		return FeeSchedule{TransactionType: txType, Currency: currency, FeeMode: FeeModeFixed, FixedFee: 0, Active: true}, nil
	}
	if err != nil {
		return FeeSchedule{}, mapPGError(err)
	}
	return fs, nil
}

func systemFeeAccountID(ctx context.Context, tx pgx.Tx, currency string) (string, error) {
	code := fmt.Sprintf("SYS-4100-%s", strings.ToUpper(strings.TrimSpace(currency)))
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM ledger.ledger_accounts WHERE code = $1`, code).Scan(&id)
	if err != nil {
		return "", mapPGError(err)
	}
	return id, nil
}

func checkDebitLimitsTx(ctx context.Context, tx pgx.Tx, accountID string, amount int64) error {
	var singleLim, dailyLim, monthlyLim int64
	if err := tx.QueryRow(ctx, `
		SELECT single_debit_limit, daily_debit_limit, monthly_debit_limit
		FROM accounts.account_limits
		WHERE account_id = $1::uuid`, accountID).Scan(&singleLim, &dailyLim, &monthlyLim); err != nil {
		return mapPGError(err)
	}
	if amount > singleLim {
		return fmt.Errorf("%w: exceeds single debit limit", ErrLimitExceeded)
	}
	var dailyUsed, monthlyUsed int64
	if err := tx.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN je.posted_at >= date_trunc('day', now()) THEN je.amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN je.posted_at >= date_trunc('month', now()) THEN je.amount ELSE 0 END), 0)
		FROM ledger.journal_entries je
		JOIN accounts.wallets w ON w.ledger_account_id = je.ledger_account_id
		WHERE w.account_id = $1::uuid
		  AND je.currency = w.currency
		  AND je.side = 'DEBIT'
		  AND je.posted_at >= date_trunc('month', now())`, accountID).Scan(&dailyUsed, &monthlyUsed); err != nil {
		return err
	}
	if next, err := money.SafeAdd(dailyUsed, amount); err != nil || next > dailyLim {
		return fmt.Errorf("%w: exceeds daily debit limit", ErrLimitExceeded)
	}
	if next, err := money.SafeAdd(monthlyUsed, amount); err != nil || next > monthlyLim {
		return fmt.Errorf("%w: exceeds monthly debit limit", ErrLimitExceeded)
	}
	return nil
}

func checkCreditLimitsTx(ctx context.Context, tx pgx.Tx, accountID, ledgerAccountID string, amount int64) error {
	var dailyCreditLim, maxBalanceLim int64
	if err := tx.QueryRow(ctx, `
		SELECT daily_credit_limit, max_balance_limit
		FROM accounts.account_limits
		WHERE account_id = $1::uuid`, accountID).Scan(&dailyCreditLim, &maxBalanceLim); err != nil {
		return mapPGError(err)
	}
	var dailyCredited int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(je.amount), 0)
		FROM ledger.journal_entries je
		JOIN accounts.wallets w ON w.ledger_account_id = je.ledger_account_id
		WHERE w.account_id = $1::uuid
		  AND je.currency = w.currency
		  AND je.side = 'CREDIT'
		  AND je.posted_at >= date_trunc('day', now())`, accountID).Scan(&dailyCredited); err != nil {
		return err
	}
	if next, err := money.SafeAdd(dailyCredited, amount); err != nil || next > dailyCreditLim {
		return fmt.Errorf("%w: exceeds daily credit limit", ErrLimitExceeded)
	}
	var currentBal int64
	if err := tx.QueryRow(ctx, `SELECT posted_balance FROM ledger.balance_projections WHERE ledger_account_id = $1::uuid`, ledgerAccountID).Scan(&currentBal); err != nil {
		return mapPGError(err)
	}
	if next, err := money.SafeAdd(currentBal, amount); err != nil || next > maxBalanceLim {
		return fmt.Errorf("%w: exceeds max balance limit", ErrLimitExceeded)
	}
	return nil
}

func transitionStatusTx(ctx context.Context, tx pgx.Tx, t *Transaction, to, actorID, reason string, meta map[string]any) error {
	if !CanTransition(t.Status, to) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, t.Status, to)
	}
	from := t.Status
	err := tx.QueryRow(ctx, `
		UPDATE transactions.transactions
		SET status = $2, version = version + 1, updated_at = now()
		WHERE id = $1::uuid
		RETURNING version, updated_at`, t.ID, to).Scan(&t.Version, &t.UpdatedAt)
	if err != nil {
		return mapPGError(err)
	}
	t.Status = to
	return appendStateHistory(ctx, tx, t.ID, from, to, actorID, reason, meta)
}

func appendStateHistory(ctx context.Context, tx pgx.Tx, txID, from, to, actorID, reason string, meta map[string]any) error {
	raw, err := json.Marshal(nonNilMap(meta))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO transactions.transaction_state_history
		    (transaction_id, from_status, to_status, actor_user_id, reason, metadata)
		VALUES ($1::uuid, nullif($2,''), $3, nullif($4,'')::uuid, $5, $6::jsonb)`,
		txID, from, to, actorID, reason, string(raw))
	return err
}

func (e *Engine) requirePermission(ctx context.Context, p Principal, perm, resourceID, ownerID, tenantID string) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	if e.auth == nil {
		if ownerID != "" && p.UserID != ownerID {
			return ErrForbidden
		}
		return nil
	}
	ok, err := e.auth.HasPermission(ctx, p, perm, resourceID, ownerID, tenantID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func (e *Engine) canAccessOwner(ctx context.Context, p Principal, perm, resourceID, ownerID, tenantID string) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	if p.UserID == ownerID {
		return e.requirePermission(ctx, p, perm, resourceID, ownerID, tenantID)
	}
	if e.auth == nil {
		return ErrForbidden
	}
	// Non-owner access requires BOTH the requested operation permission and an
	// elevated authorizer/audit permission. This prevents roles that only hold
	// transaction.authorize (e.g. OPERATIONS) from initiating transfers on behalf
	// of another customer.
	ok, err := e.auth.HasPermission(ctx, p, perm, resourceID, ownerID, tenantID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	elevated := []string{"transaction.authorize"}
	if perm == "transaction.read" {
		elevated = append(elevated, "ledger.read", "account.manage")
	}
	for _, ep := range elevated {
		ok, err := e.auth.HasPermission(ctx, p, ep, resourceID, ownerID, tenantID)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return ErrForbidden
}

func writeAudit(ctx context.Context, tx pgx.Tx, actorID, tenantID, eventType, resourceType, resourceID string, meta map[string]any) error {
	raw, err := json.Marshal(nonNilMap(meta))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit.events (actor_user_id, tenant_id, event_type, resource_type, resource_id, metadata)
		VALUES (nullif($1,'')::uuid, nullif($2,'')::uuid, $3, $4, $5, $6::jsonb)`,
		actorID, tenantID, eventType, resourceType, resourceID, string(raw))
	return err
}

func writeOutbox(ctx context.Context, tx pgx.Tx, aggregateType, aggregateID, eventType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO platform.outbox_events (aggregate_type, aggregate_id, event_type, payload)
		VALUES ($1, $2, $3, $4::jsonb)`,
		aggregateType, aggregateID, eventType, string(raw))
	return err
}

func lockIdempotencyScope(ctx context.Context, tx pgx.Tx, scope, key string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int, $2::int)`, hashInt32(scope), hashInt32(key))
	return err
}

func checkIdempotency(ctx context.Context, tx pgx.Tx, scope, key string, requestHash []byte) ([]byte, bool, error) {
	var storedHash, storedBody []byte
	err := tx.QueryRow(ctx, `
		SELECT request_hash, response_body
		FROM platform.idempotency_records
		WHERE scope = $1 AND idempotency_key = $2`, scope, key).Scan(&storedHash, &storedBody)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if string(storedHash) != string(requestHash) {
		return nil, false, ErrIdempotencyConflict
	}
	return storedBody, true, nil
}

func saveIdempotency(ctx context.Context, tx pgx.Tx, scope, key string, requestHash []byte, code int, body any, resourceID string) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO platform.idempotency_records (scope, idempotency_key, request_hash, status, response_code, response_body, resource_id)
		VALUES ($1, $2, $3, 'COMPLETED', $4, $5::jsonb, nullif($6,'')::uuid)`,
		scope, key, requestHash, code, string(raw), resourceID)
	return err
}

func hashPayload(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	return sum[:], nil
}

func hashInt32(s string) int32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return int32(h.Sum32())
}

func generateReference(prefix string) string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000_000_000))
	return fmt.Sprintf("%s-%s-%012d", prefix, time.Now().UTC().Format("20060102"), n.Int64())
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func isValidUUID(s string) bool {
	_, err := uuid.Parse(strings.TrimSpace(s))
	return err == nil
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return fmt.Errorf("%w: %s", ErrIdempotencyConflict, pgErr.ConstraintName)
		case "23503":
			return fmt.Errorf("%w: %s", ErrInvalidInput, pgErr.ConstraintName)
		case "23514":
			if strings.Contains(pgErr.ConstraintName, "balance_projections") {
				return ErrInsufficientFunds
			}
			return fmt.Errorf("%w: %s", ErrInvalidInput, pgErr.ConstraintName)
		}
	}
	return err
}
