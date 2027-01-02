// Package financial implements Phase 4 Financial Core: accounts, wallets,
// double-entry ledger, internal transfers, statements, idempotency,
// transactional outbox, and audit trail backed exclusively by PostgreSQL.
package financial

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/metrics"
)

type Principal = identity.Principal

// Authorizer checks RBAC permissions using the identity module.
type Authorizer interface {
	HasPermission(ctx context.Context, p Principal, permission, resourceID, ownerID, tenantID string) (bool, error)
}

// Service coordinates account, wallet, transfer, and double-entry ledger
// operations. PostgreSQL is the sole financial source of truth; Redis is
// never used for balances, locks, or financial state.
type Service struct {
	db      *pgxpool.Pool
	auth    Authorizer
	metrics *metrics.Metrics
}

// SetMetrics attaches Prometheus collectors. It is optional so tests and
// embedders can run the service without observability.
func (s *Service) SetMetrics(m *metrics.Metrics) { s.metrics = m }

// NewService constructs the financial core service.
func NewService(db *pgxpool.Pool, auth Authorizer) (*Service, error) {
	if db == nil {
		return nil, errors.New("financial database pool is required")
	}
	return &Service{db: db, auth: auth}, nil
}

func (s *Service) requirePermission(ctx context.Context, p Principal, perm, resourceID, ownerID, tenantID string) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	if s.auth == nil {
		// In unit/concurrency tests without an auth service, allow owner or system principal.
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
	// Non-owner access requires BOTH the operation permission and an elevated
	// operational/financial/audit permission so customers cannot access other
	// customers' accounts or wallets (IDOR) and read-only elevated roles cannot
	// initiate transfers or create wallets on someone else's behalf.
	if s.auth == nil {
		return ErrForbidden
	}
	ok, err := s.auth.HasPermission(ctx, p, perm, resourceID, ownerID, tenantID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	elevatedPerms := []string{"account.manage"}
	if perm == "account.read" || perm == "wallet.read" {
		elevatedPerms = append(elevatedPerms, "ledger.read")
	}
	for _, ep := range elevatedPerms {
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

// writeAudit appends an immutable audit event within the caller's transaction.
func writeAudit(ctx context.Context, tx pgx.Tx, actorUserID, tenantID, eventType, resourceType, resourceID string, meta map[string]any) error {
	raw, err := json.Marshal(nonNilMap(meta))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit.events (actor_user_id, tenant_id, event_type, resource_type, resource_id, metadata)
		VALUES (nullif($1,'')::uuid, nullif($2,'')::uuid, $3, $4, $5, $6::jsonb)`,
		actorUserID, tenantID, eventType, resourceType, resourceID, string(raw))
	return err
}

// writeOutbox inserts a transactional outbox event in the same PostgreSQL
// transaction as the financial mutation.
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

// lockIdempotencyScope acquires a transaction-scoped PostgreSQL advisory lock
// for (scope, key) so concurrent requests carrying the same idempotency key
// serialize cleanly: the first commits the result and subsequent callers read
// the committed idempotency record without duplicate posting or unique-key errors.
func lockIdempotencyScope(ctx context.Context, tx pgx.Tx, scope, key string) error {
	k1 := hashInt32(scope)
	k2 := hashInt32(key)
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int, $2::int)`, k1, k2)
	return err
}

// checkIdempotency looks up an existing completed idempotency record.
// Returns (rawResponseBody, found, err). If the key exists with a different
// request hash, returns ErrIdempotencyConflict.
func checkIdempotency(ctx context.Context, tx pgx.Tx, scope, key string, requestHash []byte) ([]byte, bool, error) {
	var storedHash []byte
	var storedBody []byte
	err := tx.QueryRow(ctx, `
		SELECT request_hash, response_body
		FROM platform.idempotency_records
		WHERE scope = $1 AND idempotency_key = $2`,
		scope, key).Scan(&storedHash, &storedBody)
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

func saveIdempotency(ctx context.Context, tx pgx.Tx, scope, key string, requestHash []byte, statusCode int, body any, resourceID string) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO platform.idempotency_records (scope, idempotency_key, request_hash, status, response_code, response_body, resource_id)
		VALUES ($1, $2, $3, 'COMPLETED', $4, $5::jsonb, nullif($6,'')::uuid)`,
		scope, key, requestHash, statusCode, string(raw), resourceID)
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

func generateAccountNumber(prefix string) string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000_000_000))
	return fmt.Sprintf("%s%012d", prefix, n.Int64())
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
		case "23505": // unique_violation
			return fmt.Errorf("%w: %s", ErrConflict, pgErr.ConstraintName)
		case "23503": // foreign_key_violation
			return fmt.Errorf("%w: %s", ErrInvalidInput, pgErr.ConstraintName)
		case "23514": // check_violation
			if strings.Contains(pgErr.ConstraintName, "balance_projections") {
				return ErrInsufficientFunds
			}
			return fmt.Errorf("%w: %s", ErrInvalidInput, pgErr.ConstraintName)
		}
	}
	return err
}

// defaultLimitsForCurrency returns sensible currency-scaled default limits in
// minor units so IDR (precision 0) and USD (precision 2) have realistic bounds.
func defaultLimitsForCurrency(currency string) (singleDebit, dailyDebit, monthlyDebit, dailyCredit, maxBalance int64) {
	switch strings.ToUpper(currency) {
	case "IDR":
		return 50_000_000, 200_000_000, 1_000_000_000, 500_000_000, 2_000_000_000
	case "JPY":
		return 500_000, 2_000_000, 10_000_000, 5_000_000, 20_000_000
	case "BHD":
		return 1_000_000, 5_000_000, 25_000_000, 10_000_000, 50_000_000
	default: // USD, SGD, EUR, MYR (precision 2)
		return 500_000, 2_000_000, 10_000_000, 5_000_000, 20_000_000
	}
}
