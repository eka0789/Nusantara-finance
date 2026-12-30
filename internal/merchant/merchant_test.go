package merchant_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/merchant"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
)

func openMerchantTestPool(t *testing.T) (*pgxpool.Pool, *merchant.Service) {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL merchant operations tests")
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil || !strings.HasSuffix(strings.TrimPrefix(parsed.Path, "/"), "_test") {
		t.Fatalf("refusing to run against non-test database")
	}
	if _, err := platformmigrations.Up(databaseURL); err != nil {
		t.Fatalf("migrations up: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect pool: %v", err)
	}
	t.Cleanup(func() { pool.Close() })

	stmts := []string{
		`TRUNCATE TABLE reconciliation.exceptions, reconciliation.statement_reports, reconciliation.provider_statement_lines, reconciliation.provider_statements, settlement.merchant_settlement_items, settlement.merchant_settlement_batches, settlement.settlement_schedules, merchants.merchant_transactions, merchants.api_credentials, merchants.merchant_users, merchants.merchants, platform.outbox_events, platform.idempotency_records, accounts.wallets, accounts.account_limits, accounts.account_holders, accounts.accounts RESTART IDENTITY CASCADE`,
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
			t.Fatalf("clean (%s): %v", q, err)
		}
	}

	svc, err := merchant.NewService(pool, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return pool, svc
}

func newUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool) identity.Principal {
	t.Helper()
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO identity.users (email, status) VALUES ($1, 'active') RETURNING id::text`,
		fmt.Sprintf("mrc-%s@example.test", uuid.NewString())).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return identity.Principal{UserID: id}
}

func TestMerchantOperationsSettlementAndReconciliationAnomalies(t *testing.T) {
	pool, svc := openMerchantTestPool(t)
	ctx := context.Background()
	owner := newUser(t, ctx, pool)
	cashier := newUser(t, ctx, pool)
	opsMaker := newUser(t, ctx, pool)
	opsChecker := newUser(t, ctx, pool)

	// 1. Onboard merchant (100 bps = 1% MDR fee).
	m, err := svc.OnboardMerchant(ctx, owner, "PT Kopi Nusantara", "PT", "01.234.567.8-901.000", "IDR", 100)
	if err != nil {
		t.Fatalf("OnboardMerchant: %v", err)
	}
	if m.VerificationStatus != "PENDING" || m.CollectionWalletID == "" || m.SettlementWalletID == "" {
		t.Fatalf("unexpected merchant: %+v", m)
	}

	// Unverified merchant cannot create API credentials or collect payments.
	if _, err := svc.CreateAPICredential(ctx, owner, m.ID, "POS Key", nil); !errors.Is(err, merchant.ErrMerchantNotVerified) {
		t.Fatalf("expected ErrMerchantNotVerified for credentials, got %v", err)
	}
	if _, err := svc.CollectPayment(ctx, owner, m.ID, "SANDBOX_MOCK", "PR-BLOCKED", 100_000, "col-blk-"+uuid.NewString(), "Blocked"); !errors.Is(err, merchant.ErrMerchantNotVerified) {
		t.Fatalf("expected ErrMerchantNotVerified for collection, got %v", err)
	}

	// 2. Verify business + add team member + issue & validate hashed API credentials.
	if _, err := svc.VerifyMerchant(ctx, opsChecker, m.ID, "VERIFIED", "NIB and NPWP verified"); err != nil {
		t.Fatalf("VerifyMerchant: %v", err)
	}
	if _, err := svc.AddMerchantUser(ctx, owner, m.ID, cashier.UserID, "CASHIER"); err != nil {
		t.Fatalf("AddMerchantUser: %v", err)
	}
	cred, err := svc.CreateAPICredential(ctx, owner, m.ID, "Production POS", []string{"payments:collect"})
	if err != nil || cred.KeyID == "" || cred.PlainSecret == "" {
		t.Fatalf("CreateAPICredential: %+v err=%v", cred, err)
	}
	gotMID, err := svc.ValidateAPICredential(ctx, cred.KeyID, cred.PlainSecret)
	if err != nil || gotMID != m.ID {
		t.Fatalf("ValidateAPICredential: got=%q err=%v", gotMID, err)
	}
	if _, err := svc.ValidateAPICredential(ctx, cred.KeyID, "wrong-secret"); !errors.Is(err, merchant.ErrInvalidCredential) {
		t.Fatalf("expected ErrInvalidCredential, got %v", err)
	}

	// 3. Collect 4 merchant payments (gross 100,000 each -> fee 1,000, net 99,000 each):
	//    - PR-MATCH-1    -> will match cleanly
	//    - PR-MISMATCH-2 -> provider statement will report wrong amount (95,000 vs 100,000)
	//    - PR-DELAYED-3  -> provider statement will report settledAt 36h later (> 24h threshold)
	//    - PR-MISSING-4  -> absent from provider statement (MISSING_PROVIDER)
	refs := []string{"PR-MATCH-1", "PR-MISMATCH-2", "PR-DELAYED-3", "PR-MISSING-4"}
	for _, ref := range refs {
		mt, err := svc.CollectPayment(ctx, cashier, m.ID, "SANDBOX_MOCK", ref, 100_000, "idem-"+ref, "Sale "+ref)
		if err != nil || mt.FeeAmount != 1_000 || mt.NetAmount != 99_000 {
			t.Fatalf("CollectPayment(%s): %+v err=%v", ref, mt, err)
		}
	}

	// Dashboard check before settlement: collection wallet = 396,000 (4 * 99,000), settlement wallet = 0.
	dashBefore, err := svc.GetMerchantDashboard(ctx, owner, m.ID)
	if err != nil || dashBefore.CollectionWalletBalance != 396_000 || dashBefore.SettlementWalletBalance != 0 || dashBefore.UnsettledCount != 4 {
		t.Fatalf("unexpected dashboard before settlement: %+v err=%v", dashBefore, err)
	}

	// 4. Configure settlement schedule (2,000 IDR fixed settlement fee) & run Maker-Checker Settlement!
	if _, err := svc.UpdateSettlementSchedule(ctx, opsMaker, m.ID, "DAILY", 2_000, 0, 10_000); err != nil {
		t.Fatalf("UpdateSettlementSchedule: %v", err)
	}
	batch, err := svc.CreateSettlementBatch(ctx, opsMaker, m.ID)
	if err != nil || batch.Status != "PENDING_APPROVAL" || batch.GrossAmount != 396_000 || batch.FeeAmount != 2_000 || batch.NetAmount != 394_000 {
		t.Fatalf("CreateSettlementBatch: %+v err=%v", batch, err)
	}
	// Maker cannot approve their own settlement batch!
	if _, err := svc.ApproveSettlementBatch(ctx, opsMaker, batch.ID); !errors.Is(err, merchant.ErrMakerCheckerConflict) {
		t.Fatalf("expected ErrMakerCheckerConflict, got %v", err)
	}
	// Distinct checker approves -> APPROVED.
	if _, err := svc.ApproveSettlementBatch(ctx, opsChecker, batch.ID); err != nil {
		t.Fatalf("ApproveSettlementBatch: %v", err)
	}
	// Execute settlement (reconciles directly against posted ledger entries!).
	execBatch, err := svc.ExecuteSettlementBatch(ctx, opsMaker, batch.ID)
	if err != nil || execBatch.Status != "EXECUTED" || execBatch.JournalID == "" {
		t.Fatalf("ExecuteSettlementBatch: %+v err=%v", execBatch, err)
	}

	// Immutable settlement reference & executed batch DB trigger check.
	if _, err := pool.Exec(ctx, `UPDATE settlement.merchant_settlement_batches SET reference = 'MSTL-TAMPERED' WHERE id = $1::uuid`, batch.ID); err == nil {
		t.Fatalf("DB trigger failed to protect immutable settlement batch reference")
	}

	// Dashboard check after settlement: collection wallet = 0, settlement wallet = 394,000, settledCount = 4.
	dashAfter, err := svc.GetMerchantDashboard(ctx, owner, m.ID)
	if err != nil || dashAfter.CollectionWalletBalance != 0 || dashAfter.SettlementWalletBalance != 394_000 || dashAfter.SettledCount != 4 {
		t.Fatalf("unexpected dashboard after settlement: %+v err=%v", dashAfter, err)
	}

	// 5. Provider Statement Reconciliation testing ALL anomaly types:
	//    matched, amount mismatch, duplicate, delayed, missing internal, missing provider!
	now := time.Now().UTC()
	report, err := svc.ImportAndReconcileStatement(ctx, opsChecker, merchant.ImportStatementRequest{
		ProviderCode:       "SANDBOX_MOCK",
		StatementReference: "STMT-" + uuid.NewString()[:8],
		Currency:           "IDR",
		PeriodStart:        now.Add(-time.Hour),
		PeriodEnd:          now.Add(time.Hour),
		DelayThresholdSec:  86400, // 24h
		Lines: []merchant.ProviderStatementLineInput{
			{ProviderReference: "PR-MATCH-1", Amount: 100_000, Currency: "IDR", ProviderStatus: "SETTLED", SettledAt: now},
			{ProviderReference: "PR-MATCH-1", Amount: 100_000, Currency: "IDR", ProviderStatus: "SETTLED", SettledAt: now},                       // DUPLICATE
			{ProviderReference: "PR-MISMATCH-2", Amount: 95_000, Currency: "IDR", ProviderStatus: "SETTLED", SettledAt: now},                     // AMOUNT_MISMATCH
			{ProviderReference: "PR-DELAYED-3", Amount: 100_000, Currency: "IDR", ProviderStatus: "SETTLED", SettledAt: now.Add(36 * time.Hour)}, // DELAYED
			{ProviderReference: "PR-GHOST-5", Amount: 50_000, Currency: "IDR", ProviderStatus: "SETTLED", SettledAt: now},                        // MISSING_INTERNAL
			// PR-MISSING-4 intentionally omitted -> MISSING_PROVIDER
		},
	})
	if err != nil {
		t.Fatalf("ImportAndReconcileStatement: %v", err)
	}
	if report.Status != "COMPLETED_WITH_EXCEPTIONS" ||
		report.MatchedCount != 1 ||
		report.DuplicateCount != 1 ||
		report.AmountMismatchCount != 1 ||
		report.DelayedCount != 1 ||
		report.MissingInternalCount != 1 ||
		report.MissingProviderCount != 1 ||
		len(report.Exceptions) != 5 {
		t.Fatalf("unexpected reconciliation report: %+v", report)
	}

	// 6. Exception resolution workflow.
	resolved, err := svc.ResolveReconciliationException(ctx, opsChecker, report.Exceptions[0].ID, "RESOLVED", "Verified with partner ops")
	if err != nil || resolved.Status != "RESOLVED" {
		t.Fatalf("ResolveReconciliationException: %+v err=%v", resolved, err)
	}

	// 7. Verify global ledger trial balance & projection parity invariants.
	var unbalanced, drifted int
	_ = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM (
			SELECT currency FROM ledger.journal_entries GROUP BY currency
			HAVING SUM(CASE WHEN side='DEBIT' THEN amount ELSE 0 END) <> SUM(CASE WHEN side='CREDIT' THEN amount ELSE 0 END)
		) x`).Scan(&unbalanced)
	_ = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM ledger.balance_projections bp
		LEFT JOIN (
			SELECT je.ledger_account_id,
			       COALESCE(SUM(CASE WHEN je.side = la.normal_balance THEN je.amount ELSE -je.amount END), 0) AS derived
			FROM ledger.journal_entries je
			JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
			GROUP BY je.ledger_account_id
		) d ON d.ledger_account_id = bp.ledger_account_id
		WHERE bp.posted_balance <> COALESCE(d.derived, 0)`).Scan(&drifted)
	if unbalanced != 0 || drifted != 0 {
		t.Fatalf("financial invariants violated: unbalanced=%d drifted=%d", unbalanced, drifted)
	}
}
