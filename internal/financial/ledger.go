package financial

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

// ListChartOfAccounts returns all active chart-of-accounts entries.
func (s *Service) ListChartOfAccounts(ctx context.Context, p Principal) ([]ChartOfAccount, error) {
	if err := s.requirePermission(ctx, p, "ledger.read", "", p.UserID, p.TenantID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
		SELECT id::text, code, name, category, normal_balance, coalesce(parent_code,''),
		       is_system, allow_negative, active, created_at
		FROM ledger.chart_of_accounts
		ORDER BY code ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ChartOfAccount, 0)
	for rows.Next() {
		var c ChartOfAccount
		if err := rows.Scan(&c.ID, &c.Code, &c.Name, &c.Category, &c.NormalBalance, &c.ParentCode,
			&c.IsSystem, &c.AllowNegative, &c.Active, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CreateLedgerAccount provisions a standalone ledger account (e.g. treasury,
// suspense, revenue, expense) together with its zeroed balance projection.
func (s *Service) CreateLedgerAccount(ctx context.Context, p Principal, code, chartCode, name, currency string, allowNegative bool) (LedgerAccount, error) {
	if err := s.requirePermission(ctx, p, "ledger.post", "", p.UserID, p.TenantID); err != nil {
		return LedgerAccount{}, err
	}
	spec, err := money.LookupCurrency(currency)
	if err != nil {
		return LedgerAccount{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	code = strings.TrimSpace(code)
	name = strings.TrimSpace(name)
	chartCode = strings.TrimSpace(chartCode)
	if len(code) < 3 || len(name) < 2 || chartCode == "" {
		return LedgerAccount{}, ErrInvalidInput
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return LedgerAccount{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var normalBalance string
	err = tx.QueryRow(ctx, `SELECT normal_balance FROM ledger.chart_of_accounts WHERE code = $1 AND active = true`, chartCode).
		Scan(&normalBalance)
	if err != nil {
		return LedgerAccount{}, mapPGError(err)
	}

	var la LedgerAccount
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger.ledger_accounts (code, chart_account_code, name, currency, normal_balance, owner_user_id, tenant_id, is_system, allow_negative, status)
		VALUES ($1, $2, $3, $4, $5, nullif($6,'')::uuid, nullif($7,'')::uuid, false, $8, 'ACTIVE')
		RETURNING id::text, code, chart_account_code, name, trim(currency), normal_balance,
		          coalesce(owner_user_id::text,''), coalesce(tenant_id::text,''), is_system, allow_negative, status, created_at`,
		code, chartCode, name, spec.Code, normalBalance, p.UserID, p.TenantID, allowNegative).
		Scan(&la.ID, &la.Code, &la.ChartAccountCode, &la.Name, &la.Currency, &la.NormalBalance,
			&la.OwnerUserID, &la.TenantID, &la.IsSystem, &la.AllowNegative, &la.Status, &la.CreatedAt)
	if err != nil {
		return LedgerAccount{}, mapPGError(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO ledger.balance_projections (ledger_account_id, currency, normal_balance, allow_negative)
		VALUES ($1::uuid, $2, $3, $4)`,
		la.ID, la.Currency, la.NormalBalance, la.AllowNegative)
	if err != nil {
		return LedgerAccount{}, mapPGError(err)
	}

	if err := writeAudit(ctx, tx, p.UserID, p.TenantID, "ledger.account.created", "ledger_account", la.ID, map[string]any{
		"code":      la.Code,
		"chartCode": la.ChartAccountCode,
		"currency":  la.Currency,
	}); err != nil {
		return LedgerAccount{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return LedgerAccount{}, mapPGError(err)
	}
	return la, nil
}

// GetLedgerAccount fetches a ledger account with its current balance projection.
func (s *Service) GetLedgerAccount(ctx context.Context, p Principal, ledgerAccountID string) (LedgerAccount, error) {
	if err := s.requirePermission(ctx, p, "ledger.read", ledgerAccountID, p.UserID, p.TenantID); err != nil {
		return LedgerAccount{}, err
	}
	if !isValidUUID(ledgerAccountID) {
		return LedgerAccount{}, ErrInvalidInput
	}
	var la LedgerAccount
	err := s.db.QueryRow(ctx, `
		SELECT la.id::text, la.code, la.chart_account_code, la.name, trim(la.currency), la.normal_balance,
		       coalesce(la.owner_user_id::text,''), coalesce(la.tenant_id::text,''), la.is_system,
		       la.allow_negative, la.status, bp.posted_balance, bp.available_balance, bp.version, la.created_at
		FROM ledger.ledger_accounts la
		JOIN ledger.balance_projections bp ON bp.ledger_account_id = la.id
		WHERE la.id = $1::uuid`, ledgerAccountID).
		Scan(&la.ID, &la.Code, &la.ChartAccountCode, &la.Name, &la.Currency, &la.NormalBalance,
			&la.OwnerUserID, &la.TenantID, &la.IsSystem, &la.AllowNegative, &la.Status,
			&la.PostedBalance, &la.AvailableBalance, &la.Version, &la.CreatedAt)
	if err != nil {
		return LedgerAccount{}, mapPGError(err)
	}
	if p.TenantID != "" && la.TenantID != "" && p.TenantID != la.TenantID {
		return LedgerAccount{}, ErrForbidden
	}
	return la, nil
}

// PostJournal atomically posts a balanced double-entry journal with idempotency,
// deterministic PostgreSQL row locking, no-overspending checks, balance projection
// updates, transactional outbox, and append-only audit trail.
func (s *Service) PostJournal(ctx context.Context, p Principal, req PostJournalRequest) (JournalTransaction, error) {
	start := time.Now()
	jrn, err := s.postJournal(ctx, p, req)
	s.metrics.ObserveLedgerPost(time.Since(start), err)
	return jrn, err
}

func (s *Service) postJournal(ctx context.Context, p Principal, req PostJournalRequest) (JournalTransaction, error) {
	if err := s.requirePermission(ctx, p, "ledger.post", "", p.UserID, p.TenantID); err != nil {
		return JournalTransaction{}, err
	}
	if err := validateJournalRequest(req); err != nil {
		return JournalTransaction{}, err
	}

	reqHash, err := hashPayload(req)
	if err != nil {
		return JournalTransaction{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return JournalTransaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	const idemScope = "ledger.post_journal"
	if req.IdempotencyKey != "" {
		if err := lockIdempotencyScope(ctx, tx, idemScope, req.IdempotencyKey); err != nil {
			return JournalTransaction{}, err
		}
		if cached, found, err := checkIdempotency(ctx, tx, idemScope, req.IdempotencyKey, reqHash); err != nil {
			return JournalTransaction{}, err
		} else if found {
			var prev JournalTransaction
			if err := json.Unmarshal(cached, &prev); err != nil {
				return JournalTransaction{}, err
			}
			return prev, nil
		}
	}

	jrn, err := postJournalTx(ctx, tx, p, req, "", false)
	if err != nil {
		return JournalTransaction{}, err
	}

	if req.IdempotencyKey != "" {
		if err := saveIdempotency(ctx, tx, idemScope, req.IdempotencyKey, reqHash, 201, jrn, jrn.ID); err != nil {
			return JournalTransaction{}, mapPGError(err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	return jrn, nil
}

// ReverseJournal creates a new immutable REVERSAL journal with inverted DEBIT
// and CREDIT legs linked to the original journal in ledger.journal_reversals.
// Original posted journals are never mutated or deleted.
func (s *Service) ReverseJournal(ctx context.Context, p Principal, originalJournalID, reason, idempotencyKey string) (JournalTransaction, error) {
	if err := s.requirePermission(ctx, p, "ledger.reverse", originalJournalID, p.UserID, p.TenantID); err != nil {
		return JournalTransaction{}, err
	}
	reason = strings.TrimSpace(reason)
	if !isValidUUID(originalJournalID) || reason == "" {
		return JournalTransaction{}, ErrInvalidInput
	}

	reqHash, err := hashPayload(map[string]string{
		"originalJournalId": originalJournalID,
		"reason":            reason,
	})
	if err != nil {
		return JournalTransaction{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return JournalTransaction{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	const idemScope = "ledger.reverse_journal"
	if idempotencyKey != "" {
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
	}

	// Row-lock the original journal header to serialize concurrent reversal attempts.
	var origRef, origCurrency, origDesc, origTenantID string
	err = tx.QueryRow(ctx, `
		SELECT reference, trim(currency), description, coalesce(tenant_id::text,'')
		FROM ledger.journal_transactions
		WHERE id = $1::uuid
		FOR UPDATE`, originalJournalID).Scan(&origRef, &origCurrency, &origDesc, &origTenantID)
	if err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	if p.TenantID != "" && origTenantID != "" && p.TenantID != origTenantID {
		return JournalTransaction{}, ErrForbidden
	}
	// Transaction-engine journals must be reversed through ReverseTransaction so
	// the transaction status, history, and ledger stay consistent.
	var ownedByTransaction bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM transactions.transactions WHERE journal_id = $1::uuid)`, originalJournalID).Scan(&ownedByTransaction); err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	if ownedByTransaction {
		return JournalTransaction{}, fmt.Errorf("%w: use transaction reversal for transaction journals", ErrInvalidInput)
	}

	var alreadyReversed bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ledger.journal_reversals WHERE original_journal_id = $1::uuid)`, originalJournalID).
		Scan(&alreadyReversed)
	if err != nil {
		return JournalTransaction{}, err
	}
	if alreadyReversed {
		return JournalTransaction{}, ErrAlreadyReversed
	}

	rows, err := tx.Query(ctx, `
		SELECT ledger_account_id::text, side, amount, description
		FROM ledger.journal_entries
		WHERE journal_id = $1::uuid
		ORDER BY entry_index ASC`, originalJournalID)
	if err != nil {
		return JournalTransaction{}, err
	}
	var inverseEntries []JournalEntryInput
	for rows.Next() {
		var laID, side, desc string
		var amt int64
		if err := rows.Scan(&laID, &side, &amt, &desc); err != nil {
			rows.Close()
			return JournalTransaction{}, err
		}
		invSide := SideCredit
		if side == SideCredit {
			invSide = SideDebit
		}
		inverseEntries = append(inverseEntries, JournalEntryInput{
			LedgerAccountID: laID,
			Side:            invSide,
			Amount:          amt,
			Description:     "Reversal: " + desc,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return JournalTransaction{}, err
	}

	revReq := PostJournalRequest{
		Reference:         generateReference("REV"),
		ExternalReference: origRef,
		JournalType:       JournalTypeReversal,
		Currency:          origCurrency,
		Description:       fmt.Sprintf("Reversal of %s: %s", origRef, reason),
		IdempotencyKey:    idempotencyKey,
		Metadata: map[string]any{
			"reversalOfId":   originalJournalID,
			"originalRef":    origRef,
			"originalDesc":   origDesc,
			"reversalReason": reason,
		},
		Entries: inverseEntries,
	}

	revJournal, err := postJournalTx(ctx, tx, p, revReq, originalJournalID, true)
	if err != nil {
		return JournalTransaction{}, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO ledger.journal_reversals (original_journal_id, reversal_journal_id, reason, reversed_by)
		VALUES ($1::uuid, $2::uuid, $3, nullif($4,'')::uuid)`,
		originalJournalID, revJournal.ID, reason, p.UserID)
	if err != nil {
		return JournalTransaction{}, mapPGError(err)
	}

	// Mark any associated internal transfer as REVERSED.
	_, err = tx.Exec(ctx, `UPDATE transactions.transfers SET status = 'REVERSED' WHERE journal_id = $1::uuid`, originalJournalID)
	if err != nil {
		return JournalTransaction{}, mapPGError(err)
	}

	if err := writeOutbox(ctx, tx, "journal", revJournal.ID, "ledger.journal.reversed", map[string]any{
		"originalJournalId": originalJournalID,
		"reversalJournalId": revJournal.ID,
		"reason":            reason,
		"currency":          revJournal.Currency,
	}); err != nil {
		return JournalTransaction{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, p.TenantID, "ledger.journal.reversed", "journal", revJournal.ID, map[string]any{
		"originalJournalId": originalJournalID,
		"reason":            reason,
	}); err != nil {
		return JournalTransaction{}, err
	}

	if idempotencyKey != "" {
		if err := saveIdempotency(ctx, tx, idemScope, idempotencyKey, reqHash, 201, revJournal, revJournal.ID); err != nil {
			return JournalTransaction{}, mapPGError(err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	return revJournal, nil
}

// GetJournal fetches a posted journal transaction and all its immutable entries.
func (s *Service) GetJournal(ctx context.Context, p Principal, journalID string) (JournalTransaction, error) {
	if err := s.requirePermission(ctx, p, "ledger.read", journalID, p.UserID, p.TenantID); err != nil {
		return JournalTransaction{}, err
	}
	if !isValidUUID(journalID) {
		return JournalTransaction{}, ErrInvalidInput
	}
	var j JournalTransaction
	var journalTenantID string
	err := s.db.QueryRow(ctx, `
		SELECT jt.id::text, jt.reference, coalesce(jt.external_reference,''), jt.journal_type,
		       trim(jt.currency), jt.status, jt.description, coalesce(jt.idempotency_key,''),
		       coalesce(jt.reversal_of_id::text,''), coalesce(jr.reversal_journal_id::text,''),
		       coalesce(jt.posted_by::text,''), jt.effective_at, jt.posted_at, jt.metadata,
		       coalesce(jt.tenant_id::text,'')
		FROM ledger.journal_transactions jt
		LEFT JOIN ledger.journal_reversals jr ON jr.original_journal_id = jt.id
		WHERE jt.id = $1::uuid`, journalID).
		Scan(&j.ID, &j.Reference, &j.ExternalReference, &j.JournalType,
			&j.Currency, &j.Status, &j.Description, &j.IdempotencyKey,
			&j.ReversalOfID, &j.ReversedByID, &j.PostedBy, &j.EffectiveAt, &j.PostedAt, &j.Metadata,
			&journalTenantID)
	if err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	if p.TenantID != "" && journalTenantID != "" && p.TenantID != journalTenantID {
		return JournalTransaction{}, ErrForbidden
	}

	rows, err := s.db.Query(ctx, `
		SELECT id::text, journal_id::text, entry_index, ledger_account_id::text, side,
		       amount, trim(currency), balance_after, description, posted_at
		FROM ledger.journal_entries
		WHERE journal_id = $1::uuid
		ORDER BY entry_index ASC`, journalID)
	if err != nil {
		return JournalTransaction{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var e JournalEntry
		if err := rows.Scan(&e.ID, &e.JournalID, &e.EntryIndex, &e.LedgerAccountID, &e.Side,
			&e.Amount, &e.Currency, &e.BalanceAfter, &e.Description, &e.PostedAt); err != nil {
			return JournalTransaction{}, err
		}
		j.Entries = append(j.Entries, e)
	}
	return j, rows.Err()
}

func validateJournalRequest(req PostJournalRequest) error {
	if _, err := money.LookupCurrency(req.Currency); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if strings.TrimSpace(req.Description) == "" {
		return fmt.Errorf("%w: description is required", ErrInvalidInput)
	}
	if len(req.Entries) < 2 {
		return fmt.Errorf("%w: journal requires at least 2 entries", ErrUnbalancedJournal)
	}
	var debitSum, creditSum int64
	for _, e := range req.Entries {
		if !isValidUUID(e.LedgerAccountID) {
			return fmt.Errorf("%w: invalid ledgerAccountId", ErrInvalidInput)
		}
		if e.Amount <= 0 {
			return fmt.Errorf("%w: entry amount must be positive", ErrInvalidInput)
		}
		var err error
		switch strings.ToUpper(e.Side) {
		case SideDebit:
			debitSum, err = money.SafeAdd(debitSum, e.Amount)
		case SideCredit:
			creditSum, err = money.SafeAdd(creditSum, e.Amount)
		default:
			return fmt.Errorf("%w: invalid entry side %q", ErrInvalidInput, e.Side)
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
	}
	if debitSum <= 0 || debitSum != creditSum {
		return fmt.Errorf("%w: debits=%d credits=%d", ErrUnbalancedJournal, debitSum, creditSum)
	}
	return nil
}

type lockedLedgerAccount struct {
	id               string
	tenantID         string
	currency         string
	normalBalance    string
	allowNegative    bool
	status           string
	postedBalance    int64
	availableBalance int64
	version          int64
}

// postJournalTx executes the core atomic double-entry posting within an open
// PostgreSQL transaction. Caller owns tx.Commit / tx.Rollback.
func postJournalTx(ctx context.Context, tx pgx.Tx, p Principal, req PostJournalRequest, reversalOfID string, allowFrozen bool) (JournalTransaction, error) {
	if err := validateJournalRequest(req); err != nil {
		return JournalTransaction{}, err
	}
	spec, _ := money.LookupCurrency(req.Currency)
	ref := strings.TrimSpace(req.Reference)
	if ref == "" {
		ref = generateReference("JRN")
	}

	// Collect unique ledger account IDs and sort lexicographically for deadlock-free row locking.
	uniqueSet := make(map[string]struct{}, len(req.Entries))
	for _, e := range req.Entries {
		uniqueSet[e.LedgerAccountID] = struct{}{}
	}
	sortedIDs := make([]string, 0, len(uniqueSet))
	for id := range uniqueSet {
		sortedIDs = append(sortedIDs, id)
	}
	sort.Strings(sortedIDs)

	rows, err := tx.Query(ctx, `
		SELECT bp.ledger_account_id::text, coalesce(la.tenant_id::text,''), trim(bp.currency), bp.normal_balance, bp.allow_negative,
		       la.status, bp.posted_balance, bp.available_balance, bp.version
		FROM ledger.balance_projections bp
		JOIN ledger.ledger_accounts la ON la.id = bp.ledger_account_id
		WHERE bp.ledger_account_id = ANY($1::uuid[])
		ORDER BY bp.ledger_account_id ASC
		FOR UPDATE`, sortedIDs)
	if err != nil {
		return JournalTransaction{}, mapPGError(err)
	}
	locked := make(map[string]*lockedLedgerAccount, len(sortedIDs))
	for rows.Next() {
		var a lockedLedgerAccount
		if err := rows.Scan(&a.id, &a.tenantID, &a.currency, &a.normalBalance, &a.allowNegative,
			&a.status, &a.postedBalance, &a.availableBalance, &a.version); err != nil {
			rows.Close()
			return JournalTransaction{}, err
		}
		locked[a.id] = &a
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return JournalTransaction{}, err
	}
	if len(locked) != len(sortedIDs) {
		return JournalTransaction{}, ErrNotFound
	}

	// Validate tenant, currency, and account status for every locked account.
	for _, id := range sortedIDs {
		a := locked[id]
		if p.TenantID != "" && a.tenantID != "" && p.TenantID != a.tenantID {
			return JournalTransaction{}, ErrForbidden
		}
		if a.currency != spec.Code {
			return JournalTransaction{}, fmt.Errorf("%w: account %s is %s, journal is %s", ErrCurrencyMismatch, a.id, a.currency, spec.Code)
		}
		switch a.status {
		case WalletStatusActive:
		case WalletStatusFrozen:
			if !allowFrozen {
				return JournalTransaction{}, ErrAccountFrozen
			}
		default:
			return JournalTransaction{}, ErrAccountClosed
		}
	}

	// Precompute balance progression for each entry and enforce no overspending.
	runningPosted := make(map[string]int64, len(sortedIDs))
	runningAvailable := make(map[string]int64, len(sortedIDs))
	for _, id := range sortedIDs {
		runningPosted[id] = locked[id].postedBalance
		runningAvailable[id] = locked[id].availableBalance
	}

	entryBalancesAfter := make([]int64, len(req.Entries))
	for i, e := range req.Entries {
		a := locked[e.LedgerAccountID]
		side := strings.ToUpper(e.Side)
		delta := e.Amount
		if side != a.normalBalance {
			delta = -e.Amount
		}
		nextPosted, err := money.SafeAdd(runningPosted[a.id], delta)
		if err != nil {
			return JournalTransaction{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		nextAvail, err := money.SafeAdd(runningAvailable[a.id], delta)
		if err != nil {
			return JournalTransaction{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		runningPosted[a.id] = nextPosted
		runningAvailable[a.id] = nextAvail
		entryBalancesAfter[i] = nextPosted
	}

	for _, id := range sortedIDs {
		a := locked[id]
		if !a.allowNegative && (runningPosted[id] < 0 || runningAvailable[id] < 0) {
			return JournalTransaction{}, ErrInsufficientFunds
		}
	}

	metaRaw, err := json.Marshal(nonNilMap(req.Metadata))
	if err != nil {
		return JournalTransaction{}, err
	}

	var j JournalTransaction
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger.journal_transactions
		    (reference, external_reference, journal_type, currency, status, description, idempotency_key, reversal_of_id, posted_by, tenant_id, metadata)
		VALUES
		    ($1, nullif($2,''), $3, $4, 'POSTED', $5, nullif($6,''), nullif($7,'')::uuid, nullif($8,'')::uuid, nullif($9,'')::uuid, $10::jsonb)
		RETURNING id::text, reference, coalesce(external_reference,''), journal_type, trim(currency),
		          status, description, coalesce(idempotency_key,''), coalesce(reversal_of_id::text,''),
		          coalesce(posted_by::text,''), effective_at, posted_at, metadata`,
		ref, req.ExternalReference, req.JournalType, spec.Code, strings.TrimSpace(req.Description),
		req.IdempotencyKey, reversalOfID, p.UserID, p.TenantID, string(metaRaw)).
		Scan(&j.ID, &j.Reference, &j.ExternalReference, &j.JournalType, &j.Currency,
			&j.Status, &j.Description, &j.IdempotencyKey, &j.ReversalOfID,
			&j.PostedBy, &j.EffectiveAt, &j.PostedAt, &j.Metadata)
	if err != nil {
		return JournalTransaction{}, mapPGError(err)
	}

	j.Entries = make([]JournalEntry, 0, len(req.Entries))
	for i, e := range req.Entries {
		var je JournalEntry
		err = tx.QueryRow(ctx, `
			INSERT INTO ledger.journal_entries
			    (journal_id, entry_index, ledger_account_id, side, amount, currency, balance_after, description, posted_at)
			VALUES
			    ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8, $9)
			RETURNING id::text, journal_id::text, entry_index, ledger_account_id::text, side,
			          amount, trim(currency), balance_after, description, posted_at`,
			j.ID, int16(i), e.LedgerAccountID, strings.ToUpper(e.Side), e.Amount,
			spec.Code, entryBalancesAfter[i], strings.TrimSpace(e.Description), j.PostedAt).
			Scan(&je.ID, &je.JournalID, &je.EntryIndex, &je.LedgerAccountID, &je.Side,
				&je.Amount, &je.Currency, &je.BalanceAfter, &je.Description, &je.PostedAt)
		if err != nil {
			return JournalTransaction{}, mapPGError(err)
		}
		j.Entries = append(j.Entries, je)
	}

	// Update balance projections in deterministic UUID order.
	for _, id := range sortedIDs {
		a := locked[id]
		if runningPosted[id] == a.postedBalance && runningAvailable[id] == a.availableBalance {
			continue
		}
		_, err = tx.Exec(ctx, `
			UPDATE ledger.balance_projections
			SET posted_balance = $2,
			    available_balance = $3,
			    version = version + 1,
			    last_journal_id = $4::uuid,
			    updated_at = now()
			WHERE ledger_account_id = $1::uuid`,
			id, runningPosted[id], runningAvailable[id], j.ID)
		if err != nil {
			return JournalTransaction{}, mapPGError(err)
		}
	}

	if err := writeOutbox(ctx, tx, "journal", j.ID, "ledger.journal.posted", map[string]any{
		"journalId":   j.ID,
		"reference":   j.Reference,
		"journalType": j.JournalType,
		"currency":    j.Currency,
		"entryCount":  len(j.Entries),
	}); err != nil {
		return JournalTransaction{}, err
	}
	if err := writeAudit(ctx, tx, p.UserID, p.TenantID, "ledger.journal.posted", "journal", j.ID, map[string]any{
		"reference":   j.Reference,
		"journalType": j.JournalType,
		"currency":    j.Currency,
	}); err != nil {
		return JournalTransaction{}, err
	}

	return j, nil
}
