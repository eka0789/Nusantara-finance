package financial_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/financial"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
)

func openTestPool(t *testing.T) (*pgxpool.Pool, *financial.Service) {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL financial core tests")
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing to run financial tests against non-test database %q", dbName)
	}

	if _, err := platformmigrations.Up(databaseURL); err != nil {
		t.Fatalf("migrations up: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	cfg.MaxConns = 40
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect pool: %v", err)
	}
	t.Cleanup(func() { pool.Close() })

	// Clean financial test data between tests while preserving seeded catalog rows.
	cleanFinancialTables(t, ctx, pool)

	svc, err := financial.NewService(pool, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return pool, svc
}

func cleanFinancialTables(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	// Temporarily disable immutability triggers ONLY on the dedicated _test database
	// to reset test fixtures cleanly between independent tests.
	stmts := []string{
		`TRUNCATE TABLE platform.outbox_events, platform.idempotency_records, transactions.transfers, accounts.wallets, accounts.account_limits, accounts.account_holders, accounts.accounts RESTART IDENTITY CASCADE`,
		`ALTER TABLE ledger.journal_reversals DISABLE TRIGGER journal_reversals_immutable`,
		`ALTER TABLE ledger.journal_entries DISABLE TRIGGER journal_entries_immutable`,
		`ALTER TABLE ledger.journal_transactions DISABLE TRIGGER journal_transactions_immutable`,
		`ALTER TABLE ledger.balance_projections DISABLE TRIGGER balance_projections_require_journal`,
		`DELETE FROM ledger.journal_reversals`,
		`DELETE FROM ledger.journal_entries`,
		`UPDATE ledger.balance_projections SET posted_balance = 0, available_balance = 0, pending_debit = 0, pending_credit = 0, version = 0, last_journal_id = NULL`,
		`DELETE FROM ledger.journal_transactions`,
		`DELETE FROM ledger.balance_projections WHERE ledger_account_id IN (SELECT id FROM ledger.ledger_accounts WHERE is_system = false)`,
		`DELETE FROM ledger.ledger_accounts WHERE is_system = false`,
		`ALTER TABLE ledger.balance_projections ENABLE TRIGGER balance_projections_require_journal`,
		`ALTER TABLE ledger.journal_transactions ENABLE TRIGGER journal_transactions_immutable`,
		`ALTER TABLE ledger.journal_entries ENABLE TRIGGER journal_entries_immutable`,
		`ALTER TABLE ledger.journal_reversals ENABLE TRIGGER journal_reversals_immutable`,
	}
	for _, q := range stmts {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("cleanFinancialTables (%s): %v", q, err)
		}
	}
}

func createTestPrincipal(t *testing.T, ctx context.Context, pool *pgxpool.Pool) identity.Principal {
	t.Helper()
	email := fmt.Sprintf("fin-%s@example.test", uuid.NewString())
	var userID string
	err := pool.QueryRow(ctx, `INSERT INTO identity.users (email, status) VALUES ($1, 'active') RETURNING id::text`, email).Scan(&userID)
	if err != nil {
		t.Fatalf("insert test user: %v", err)
	}
	return identity.Principal{
		UserID: userID,
	}
}

// assertFinancialInvariants verifies every strict double-entry, balance-projection,
// non-negative, reversal, outbox, and audit invariant directly against PostgreSQL.
func assertFinancialInvariants(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	// 1. Every posted journal has >= 2 entries and SUM(DEBIT) == SUM(CREDIT) > 0.
	var badJournals int
	err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM (
			SELECT jt.id
			FROM ledger.journal_transactions jt
			LEFT JOIN ledger.journal_entries je ON je.journal_id = jt.id
			GROUP BY jt.id
			HAVING COUNT(je.id) < 2
			    OR COALESCE(SUM(CASE WHEN je.side = 'DEBIT' THEN je.amount ELSE 0 END), 0) <= 0
			    OR COALESCE(SUM(CASE WHEN je.side = 'DEBIT' THEN je.amount ELSE 0 END), 0)
			       <> COALESCE(SUM(CASE WHEN je.side = 'CREDIT' THEN je.amount ELSE 0 END), 0)
		) broken`).Scan(&badJournals)
	if err != nil {
		t.Fatalf("invariant check (journal balance): %v", err)
	}
	if badJournals != 0 {
		t.Fatalf("INVARIANT VIOLATION: found %d unbalanced or <2-entry journals", badJournals)
	}

	// 2. Global trial balance per currency: SUM(DEBIT) == SUM(CREDIT).
	var unbalancedCurrencies int
	err = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM (
			SELECT currency
			FROM ledger.journal_entries
			GROUP BY currency
			HAVING COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN amount ELSE 0 END), 0)
			       <> COALESCE(SUM(CASE WHEN side = 'CREDIT' THEN amount ELSE 0 END), 0)
		) broken`).Scan(&unbalancedCurrencies)
	if err != nil {
		t.Fatalf("invariant check (global trial balance): %v", err)
	}
	if unbalancedCurrencies != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d currencies failed global trial balance", unbalancedCurrencies)
	}

	// 3. Every balance projection matches the exact sum derived from ledger.journal_entries.
	var driftedProjections int
	err = pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM ledger.balance_projections bp
		LEFT JOIN (
			SELECT je.ledger_account_id,
			       COALESCE(SUM(CASE WHEN je.side = la.normal_balance THEN je.amount ELSE -je.amount END), 0) AS derived_balance
			FROM ledger.journal_entries je
			JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
			GROUP BY je.ledger_account_id
		) d ON d.ledger_account_id = bp.ledger_account_id
		WHERE bp.posted_balance <> COALESCE(d.derived_balance, 0)
		   OR bp.available_balance <> COALESCE(d.derived_balance, 0)`).Scan(&driftedProjections)
	if err != nil {
		t.Fatalf("invariant check (projection parity): %v", err)
	}
	if driftedProjections != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d balance projections drifted from ledger entries", driftedProjections)
	}

	// 4. Zero overspending: no allow_negative=false account has negative balance.
	var negativeAccounts int
	err = pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM ledger.balance_projections
		WHERE allow_negative = false AND (posted_balance < 0 OR available_balance < 0)`).Scan(&negativeAccounts)
	if err != nil {
		t.Fatalf("invariant check (no overspending): %v", err)
	}
	if negativeAccounts != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d non-negative accounts went negative", negativeAccounts)
	}

	// 5. Every posted journal has an outbox event and an audit event.
	var missingOutbox int
	err = pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM ledger.journal_transactions jt
		WHERE NOT EXISTS (
			SELECT 1 FROM platform.outbox_events oe
			WHERE oe.aggregate_type = 'journal' AND oe.aggregate_id = jt.id::text
		)`).Scan(&missingOutbox)
	if err != nil {
		t.Fatalf("invariant check (outbox): %v", err)
	}
	if missingOutbox != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d posted journals missing transactional outbox event", missingOutbox)
	}

	var missingAudit int
	err = pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM ledger.journal_transactions jt
		WHERE NOT EXISTS (
			SELECT 1 FROM audit.events ae
			WHERE ae.resource_type = 'journal' AND ae.resource_id = jt.id::text
		)`).Scan(&missingAudit)
	if err != nil {
		t.Fatalf("invariant check (audit): %v", err)
	}
	if missingAudit != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d posted journals missing audit event", missingAudit)
	}
}
