package payments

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

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/money"
)

type Principal = identity.Principal

type Authorizer interface {
	HasPermission(ctx context.Context, p Principal, permission, resourceID, ownerID, tenantID string) (bool, error)
}

// Service orchestrates provider-independent payments, callbacks, refunds,
// compensation, settlement batches, and provider reconciliation.
type Service struct {
	db               *pgxpool.Pool
	auth             Authorizer
	registry         *ProviderRegistry
	webhookTolerance time.Duration
	now              func() time.Time
}

func NewService(db *pgxpool.Pool, auth Authorizer, registry *ProviderRegistry) (*Service, error) {
	if db == nil {
		return nil, errors.New("payments database pool is required")
	}
	if registry == nil {
		registry = NewProviderRegistry()
	}
	return &Service{
		db:               db,
		auth:             auth,
		registry:         registry,
		webhookTolerance: DefaultWebhookTolerance,
		now:              func() time.Time { return time.Now().UTC() },
	}, nil
}

type PaymentOrder struct {
	ID                    string          `json:"id"`
	Reference             string          `json:"reference"`
	IdempotencyKey        string          `json:"idempotencyKey"`
	OrderType             string          `json:"orderType"`
	Direction             string          `json:"direction"`
	ProviderCode          string          `json:"providerCode"`
	ProviderReference     string          `json:"providerReference,omitempty"`
	AccountID             string          `json:"accountId"`
	WalletID              string          `json:"walletId"`
	Amount                int64           `json:"amount"`
	FeeAmount             int64           `json:"feeAmount"`
	Currency              string          `json:"currency"`
	Status                string          `json:"status"`
	JournalID             string          `json:"journalId,omitempty"`
	CompensationJournalID string          `json:"compensationJournalId,omitempty"`
	RefundOfOrderID       string          `json:"refundOfOrderId,omitempty"`
	DestinationDetails    json.RawMessage `json:"destinationDetails,omitempty"`
	FailureCode           string          `json:"failureCode,omitempty"`
	FailureReason         string          `json:"failureReason,omitempty"`
	QRPayload             string          `json:"qrPayload,omitempty"`
	VANumber              string          `json:"vaNumber,omitempty"`
	ExpiresAt             *time.Time      `json:"expiresAt,omitempty"`
	SettledAt             *time.Time      `json:"settledAt,omitempty"`
	CreatedAt             time.Time       `json:"createdAt"`
	UpdatedAt             time.Time       `json:"updatedAt"`
}

type DeadLetterEvent struct {
	ID           int64           `json:"id"`
	SourceType   string          `json:"sourceType"`
	SourceID     string          `json:"sourceId"`
	ProviderCode string          `json:"providerCode"`
	Payload      json.RawMessage `json:"payload"`
	ErrorMessage string          `json:"errorMessage"`
	Attempts     int             `json:"attempts"`
	Status       string          `json:"status"`
	CreatedAt    time.Time       `json:"createdAt"`
}

type SettlementBatch struct {
	ID           string    `json:"id"`
	Reference    string    `json:"reference"`
	ProviderCode string    `json:"providerCode"`
	Currency     string    `json:"currency"`
	TotalCount   int       `json:"totalCount"`
	TotalAmount  int64     `json:"totalAmount"`
	Status       string    `json:"status"`
	SettledAt    time.Time `json:"settledAt"`
}

type ReconciliationItem struct {
	ID                string `json:"id"`
	PaymentOrderID    string `json:"paymentOrderId,omitempty"`
	ProviderReference string `json:"providerReference"`
	InternalStatus    string `json:"internalStatus"`
	ProviderStatus    string `json:"providerStatus"`
	InternalAmount    int64  `json:"internalAmount"`
	ProviderAmount    int64  `json:"providerAmount"`
	Result            string `json:"result"`
	Notes             string `json:"notes,omitempty"`
}

type ReconciliationRun struct {
	ID                   string               `json:"id"`
	ProviderCode         string               `json:"providerCode"`
	Status               string               `json:"status"`
	CheckedCount         int                  `json:"checkedCount"`
	MatchedCount         int                  `json:"matchedCount"`
	MismatchCount        int                  `json:"mismatchCount"`
	ResolvedUnknownCount int                  `json:"resolvedUnknownCount"`
	StartedAt            time.Time            `json:"startedAt"`
	CompletedAt          time.Time            `json:"completedAt"`
	Items                []ReconciliationItem `json:"items"`
}

// --- Shared transactional helpers ---

func (s *Service) requirePermission(ctx context.Context, p Principal, perm, resourceID, ownerID, tenantID string) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	if s.auth == nil {
		if ownerID != "" && p.UserID != ownerID {
			return ErrForbidden
		}
		return nil
	}
	ok, err := s.auth.HasPermission(ctx, p, perm, resourceID, ownerID, tenantID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func (s *Service) canAccessOwner(ctx context.Context, p Principal, perm, resourceID, ownerID, tenantID string) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	if p.UserID == ownerID {
		return s.requirePermission(ctx, p, perm, resourceID, ownerID, tenantID)
	}
	if s.auth == nil {
		return ErrForbidden
	}
	// Non-owner access requires BOTH the operation permission and an elevated
	// operational/financial permission. This stops settlement/reconciliation
	// roles from creating payment orders against another customer's wallet.
	ok, err := s.auth.HasPermission(ctx, p, perm, resourceID, ownerID, tenantID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	for _, ep := range []string{"settlement.manage", "payment.refund", "reconciliation.run"} {
		ok, err := s.auth.HasPermission(ctx, p, ep, resourceID, ownerID, tenantID)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return ErrForbidden
}

type walletCtx struct {
	walletID        string
	accountID       string
	ownerUserID     string
	tenantID        string
	ledgerAccountID string
	currency        string
	walletStatus    string
	accountStatus   string
}

func loadAndLockWallet(ctx context.Context, tx pgx.Tx, walletID string) (walletCtx, error) {
	var accountID string
	if err := tx.QueryRow(ctx, `SELECT account_id::text FROM accounts.wallets WHERE id = $1::uuid`, walletID).Scan(&accountID); err != nil {
		return walletCtx{}, mapPGError(err)
	}
	if _, err := tx.Exec(ctx, `SELECT id FROM accounts.accounts WHERE id = $1::uuid FOR UPDATE`, accountID); err != nil {
		return walletCtx{}, mapPGError(err)
	}
	var w walletCtx
	err := tx.QueryRow(ctx, `
		SELECT w.id::text, w.account_id::text, w.owner_user_id::text, coalesce(w.tenant_id::text,''),
		       w.ledger_account_id::text, trim(w.currency), w.status, a.status
		FROM accounts.wallets w
		JOIN accounts.accounts a ON a.id = w.account_id
		WHERE w.id = $1::uuid
		FOR UPDATE OF w`, walletID).
		Scan(&w.walletID, &w.accountID, &w.ownerUserID, &w.tenantID, &w.ledgerAccountID, &w.currency, &w.walletStatus, &w.accountStatus)
	if err != nil {
		return walletCtx{}, mapPGError(err)
	}
	if w.accountStatus != "ACTIVE" || w.walletStatus != "ACTIVE" {
		return walletCtx{}, ErrConflict
	}
	return w, nil
}

// postTwoLegJournalTx atomically posts a balanced 2-leg journal under sorted
// balance_projections row locks, updating projections, outbox, and audit.
func postTwoLegJournalTx(ctx context.Context, tx pgx.Tx, actorID, tenantID, journalType, currency, extRef, idemKey, desc, debitLA, creditLA string, amount int64, reversalOfID string) (string, error) {
	sorted := []string{debitLA, creditLA}
	sort.Strings(sorted)

	type lp struct {
		id            string
		normalBalance string
		allowNegative bool
		posted        int64
		avail         int64
	}
	rows, err := tx.Query(ctx, `
		SELECT ledger_account_id::text, normal_balance, allow_negative, posted_balance, available_balance
		FROM ledger.balance_projections
		WHERE ledger_account_id = ANY($1::uuid[])
		ORDER BY ledger_account_id ASC
		FOR UPDATE`, sorted)
	if err != nil {
		return "", mapPGError(err)
	}
	projs := make(map[string]*lp, 2)
	for rows.Next() {
		var item lp
		if err := rows.Scan(&item.id, &item.normalBalance, &item.allowNegative, &item.posted, &item.avail); err != nil {
			rows.Close()
			return "", err
		}
		projs[item.id] = &item
	}
	rows.Close()
	if len(projs) != 2 {
		return "", ErrNotFound
	}

	applyDelta := func(a *lp, side string) (int64, int64, error) {
		delta := amount
		if side != a.normalBalance {
			delta = -amount
		}
		p, err := money.SafeAdd(a.posted, delta)
		if err != nil {
			return 0, 0, err
		}
		av, err := money.SafeAdd(a.avail, delta)
		if err != nil {
			return 0, 0, err
		}
		if !a.allowNegative && (p < 0 || av < 0) {
			return 0, 0, ErrInsufficientFunds
		}
		return p, av, nil
	}

	drP, drA, err := applyDelta(projs[debitLA], "DEBIT")
	if err != nil {
		return "", err
	}
	crP, crA, err := applyDelta(projs[creditLA], "CREDIT")
	if err != nil {
		return "", err
	}

	ref := generateReference("JRN")
	var jID string
	var postedAt time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger.journal_transactions
		    (reference, external_reference, journal_type, currency, status, description, idempotency_key, reversal_of_id, posted_by, tenant_id)
		VALUES
		    ($1, nullif($2,''), $3, $4, 'POSTED', $5, nullif($6,''), nullif($7,'')::uuid, nullif($8,'')::uuid, nullif($9,'')::uuid)
		RETURNING id::text, posted_at`,
		ref, extRef, journalType, currency, desc, idemKey, reversalOfID, actorID, tenantID).Scan(&jID, &postedAt)
	if err != nil {
		return "", mapPGError(err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger.journal_entries (journal_id, entry_index, ledger_account_id, side, amount, currency, balance_after, description, posted_at)
		VALUES ($1::uuid, 0, $2::uuid, 'DEBIT', $3, $4, $5, $6, $7),
		       ($1::uuid, 1, $8::uuid, 'CREDIT', $3, $4, $9, $6, $7)`,
		jID, debitLA, amount, currency, drP, desc, postedAt, creditLA, crP); err != nil {
		return "", mapPGError(err)
	}

	for _, id := range sorted {
		pVal, aVal := crP, crA
		if id == debitLA {
			pVal, aVal = drP, drA
		}
		if _, err := tx.Exec(ctx, `
			UPDATE ledger.balance_projections
			SET posted_balance = $2, available_balance = $3, version = version + 1, last_journal_id = $4::uuid, updated_at = now()
			WHERE ledger_account_id = $1::uuid`, id, pVal, aVal, jID); err != nil {
			return "", mapPGError(err)
		}
	}

	if err := writeOutbox(ctx, tx, "journal", jID, "ledger.journal.posted", map[string]any{
		"journalId": jID, "reference": ref, "externalReference": extRef, "currency": currency,
	}); err != nil {
		return "", err
	}
	if err := writeAudit(ctx, tx, actorID, tenantID, "ledger.journal.posted", "journal", jID, map[string]any{
		"reference": ref, "externalReference": extRef,
	}); err != nil {
		return "", err
	}
	return jID, nil
}

func systemAccountIDTx(ctx context.Context, tx pgx.Tx, coaPrefix, currency string) (string, error) {
	code := fmt.Sprintf("SYS-%s-%s", coaPrefix, strings.ToUpper(strings.TrimSpace(currency)))
	var id string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM ledger.ledger_accounts WHERE code = $1`, code).Scan(&id); err != nil {
		return "", mapPGError(err)
	}
	return id, nil
}

func writeAudit(ctx context.Context, tx pgx.Tx, actorID, tenantID, eventType, resourceType, resourceID string, meta map[string]any) error {
	raw, _ := json.Marshal(nonNilMap(meta))
	_, err := tx.Exec(ctx, `
		INSERT INTO audit.events (actor_user_id, tenant_id, event_type, resource_type, resource_id, metadata)
		VALUES (nullif($1,'')::uuid, nullif($2,'')::uuid, $3, $4, $5, $6::jsonb)`,
		actorID, tenantID, eventType, resourceType, resourceID, string(raw))
	return err
}

func writeOutbox(ctx context.Context, tx pgx.Tx, aggType, aggID, eventType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO platform.outbox_events (aggregate_type, aggregate_id, event_type, payload)
		VALUES ($1, $2, $3, $4::jsonb)`, aggType, aggID, eventType, string(raw))
	return err
}

func writeDeadLetter(ctx context.Context, tx pgx.Tx, sourceType, sourceID, providerCode string, payload any, errMsg string, attempts int) error {
	raw, _ := json.Marshal(payload)
	if attempts < 1 {
		attempts = 1
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO payments.dead_letter_events (source_type, source_id, provider_code, payload, error_message, attempts)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6)`,
		sourceType, sourceID, providerCode, string(raw), errMsg, attempts)
	return err
}

func lockIdempotencyScope(ctx context.Context, tx pgx.Tx, scope, key string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int, $2::int)`, hashInt32(scope), hashInt32(key))
	return err
}

func checkIdempotency(ctx context.Context, tx pgx.Tx, scope, key string, reqHash []byte) ([]byte, bool, error) {
	var storedHash, storedBody []byte
	err := tx.QueryRow(ctx, `
		SELECT request_hash, response_body FROM platform.idempotency_records
		WHERE scope = $1 AND idempotency_key = $2`, scope, key).Scan(&storedHash, &storedBody)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if string(storedHash) != string(reqHash) {
		return nil, false, ErrIdempotencyConflict
	}
	return storedBody, true, nil
}

func saveIdempotency(ctx context.Context, tx pgx.Tx, scope, key string, reqHash []byte, code int, body any, resourceID string) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO platform.idempotency_records (scope, idempotency_key, request_hash, status, response_code, response_body, resource_id)
		VALUES ($1, $2, $3, 'COMPLETED', $4, $5::jsonb, nullif($6,'')::uuid)`,
		scope, key, reqHash, code, string(raw), resourceID)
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
			return fmt.Errorf("%w: %s", ErrConflict, pgErr.ConstraintName)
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
