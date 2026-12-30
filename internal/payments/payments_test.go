package payments_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/financial"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/payments"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
)

type unapprovedProdProvider struct{ *payments.SandboxProvider }

func (u unapprovedProdProvider) Metadata() payments.ProviderMetadata {
	return payments.ProviderMetadata{Code: "REAL_BANK_X", Name: "Unapproved Bank", IsSandbox: false, ProductionApproved: false}
}

func TestWebhookSignatureTimestampRetryAndProdGuard(t *testing.T) {
	secret := "test-sandbox-webhook-secret"
	now := time.Now().UTC()
	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"eventId":"evt-1","providerReference":"SBX-1"}`)

	sig := payments.SignWebhook(secret, ts, body)
	if err := payments.VerifyWebhookSignature(secret, ts, sig, body); err != nil {
		t.Fatalf("expected valid signature, got %v", err)
	}
	if err := payments.VerifyWebhookSignature(secret, ts, "bad"+sig[3:], body); !errors.Is(err, payments.ErrInvalidWebhookSignature) {
		t.Fatalf("expected ErrInvalidWebhookSignature, got %v", err)
	}
	if _, err := payments.ValidateWebhookTimestamp(ts, now, 5*time.Minute); err != nil {
		t.Fatalf("expected valid timestamp, got %v", err)
	}
	staleTS := strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10)
	if _, err := payments.ValidateWebhookTimestamp(staleTS, now, 5*time.Minute); !errors.Is(err, payments.ErrStaleWebhookTimestamp) {
		t.Fatalf("expected ErrStaleWebhookTimestamp, got %v", err)
	}

	// RetryWithBackoff: succeeds on attempt 3 after 2 transient errors.
	calls := 0
	val, attempts, err := payments.RetryWithBackoff(context.Background(), 3, time.Millisecond, func(context.Context) (string, error) {
		calls++
		if calls < 3 {
			return "", payments.ErrProviderTransient
		}
		return "ok", nil
	})
	if err != nil || val != "ok" || attempts != 3 {
		t.Fatalf("RetryWithBackoff: val=%q attempts=%d err=%v", val, attempts, err)
	}

	// Timeout must NOT be retried blindly.
	timeoutCalls := 0
	_, _, err = payments.RetryWithBackoff(context.Background(), 3, time.Millisecond, func(context.Context) (string, error) {
		timeoutCalls++
		return "", payments.ErrProviderTimeout
	})
	if !errors.Is(err, payments.ErrProviderTimeout) || timeoutCalls != 1 {
		t.Fatalf("expected single attempt on timeout, calls=%d err=%v", timeoutCalls, err)
	}

	// Unapproved real-money provider MUST be rejected by ProviderRegistry.
	reg := payments.NewProviderRegistry()
	if err := reg.Register(unapprovedProdProvider{payments.NewSandboxProvider("")}); !errors.Is(err, payments.ErrProviderNotApproved) {
		t.Fatalf("expected ErrProviderNotApproved, got %v", err)
	}
}

func openPaymentsTestPool(t *testing.T) (*pgxpool.Pool, *financial.Service, *payments.Service, *payments.SandboxProvider) {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL payment integration tests")
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	if !strings.HasSuffix(strings.TrimPrefix(parsed.Path, "/"), "_test") {
		t.Fatalf("refusing to run against non-test DB")
	}
	if _, err := platformmigrations.Up(databaseURL); err != nil {
		t.Fatalf("migrations up: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { pool.Close() })

	stmts := []string{
		`TRUNCATE TABLE reconciliation.reconciliation_items, reconciliation.reconciliation_runs, settlement.settlement_items, settlement.settlement_batches, payments.dead_letter_events, payments.provider_callbacks, payments.virtual_accounts, payments.qr_payments, payments.payment_orders, platform.outbox_events, platform.idempotency_records, transactions.transfers, accounts.wallets, accounts.account_limits, accounts.account_holders, accounts.accounts RESTART IDENTITY CASCADE`,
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

	finSvc, err := financial.NewService(pool, nil)
	if err != nil {
		t.Fatalf("financial.NewService: %v", err)
	}
	sandbox := payments.NewSandboxProvider("sandbox-test-secret-0123456789")
	reg := payments.NewProviderRegistry()
	if err := reg.Register(sandbox); err != nil {
		t.Fatalf("Register sandbox: %v", err)
	}
	paySvc, err := payments.NewService(pool, nil, reg)
	if err != nil {
		t.Fatalf("payments.NewService: %v", err)
	}
	return pool, finSvc, paySvc, sandbox
}

func TestSandboxPaymentsWebhooksSettlementRefundCompensationAndReconciliation(t *testing.T) {
	pool, finSvc, paySvc, sandbox := openPaymentsTestPool(t)
	ctx := context.Background()

	var userID string
	if err := pool.QueryRow(ctx, `INSERT INTO identity.users (email, status) VALUES ($1, 'active') RETURNING id::text`,
		fmt.Sprintf("pay-%s@example.test", uuid.NewString())).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	p := identity.Principal{UserID: userID}

	acc, err := finSvc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	wID := acc.Wallets[0].ID

	// 1. Create QR Payment (100,000 IDR).
	qrOrder, err := paySvc.CreateQRPayment(ctx, p, wID, payments.SandboxProviderCode, "DYNAMIC", "Kopi Nusantara", 100_000, "qr-"+uuid.NewString())
	if err != nil || qrOrder.Status != "PENDING" || qrOrder.QRPayload == "" || qrOrder.ProviderReference == "" {
		t.Fatalf("CreateQRPayment: %+v err=%v", qrOrder, err)
	}

	// Send signed webhook for QR payment.
	sendSignedWebhook := func(evtID, provRef, evtType string, amt int64) (payments.CallbackResult, error) {
		raw, _ := json.Marshal(payments.WebhookPayload{
			EventID: evtID, ProviderReference: provRef, EventType: evtType, Amount: amt, Currency: "IDR",
		})
		ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
		sig := payments.SignWebhook(sandbox.WebhookSecret(), ts, raw)
		return paySvc.ProcessWebhookCallback(ctx, payments.SandboxProviderCode, ts, sig, raw)
	}

	cb1, err := sendSignedWebhook("evt-qr-1", qrOrder.ProviderReference, "PAYMENT_SUCCEEDED", 100_000)
	if err != nil || cb1.Status != "PROCESSED" || cb1.OrderState != "COMPLETED" {
		t.Fatalf("QR webhook: %+v err=%v", cb1, err)
	}
	// Replay same eventId -> DUPLICATE, no double credit.
	cbDup, err := sendSignedWebhook("evt-qr-1", qrOrder.ProviderReference, "PAYMENT_SUCCEEDED", 100_000)
	if err != nil || cbDup.Status != "DUPLICATE" {
		t.Fatalf("expected DUPLICATE replay, got %+v err=%v", cbDup, err)
	}
	// New eventId for already COMPLETED order -> idempotent PROCESSED, no double credit.
	cbIdem, err := sendSignedWebhook("evt-qr-2", qrOrder.ProviderReference, "PAYMENT_SUCCEEDED", 100_000)
	if err != nil || cbIdem.Status != "PROCESSED" {
		t.Fatalf("expected idempotent PROCESSED, got %+v err=%v", cbIdem, err)
	}
	bal, _ := finSvc.GetWalletBalance(ctx, p, wID)
	if bal.AvailableBalance != 100_000 || !bal.Reconciled {
		t.Fatalf("expected balance 100,000 after QR webhook+replays, got %+v", bal)
	}

	// 2. Create Virtual Account (50,000 IDR) + Webhook -> PAID + COMPLETED.
	vaOrder, err := paySvc.CreateVirtualAccount(ctx, p, wID, payments.SandboxProviderCode, "SBXBANK", "Budi Santoso", 50_000, "va-"+uuid.NewString())
	if err != nil || vaOrder.VANumber == "" {
		t.Fatalf("CreateVirtualAccount: %+v err=%v", vaOrder, err)
	}
	if _, err := sendSignedWebhook("evt-va-1", vaOrder.ProviderReference, "PAYMENT_SUCCEEDED", 50_000); err != nil {
		t.Fatalf("VA webhook: %v", err)
	}
	// Update sandbox records to COMPLETED so reconciliation matches them.
	sandbox.SetStatus(qrOrder.ProviderReference, "COMPLETED", 100_000, "IDR")
	sandbox.SetStatus(vaOrder.ProviderReference, "COMPLETED", 50_000, "IDR")

	// 3. Run Settlement Batch -> settles QR + VA (total 150,000).
	batch, err := paySvc.RunSettlementBatch(ctx, p, payments.SandboxProviderCode, "IDR")
	if err != nil || batch.TotalCount != 2 || batch.TotalAmount != 150_000 {
		t.Fatalf("RunSettlementBatch: %+v err=%v", batch, err)
	}

	// 4. Refund settled VA order -> balance drops from 150,000 to 100,000.
	refundOrder, err := paySvc.RefundPaymentOrder(ctx, p, vaOrder.ID, "Order cancelled by merchant", "rfd-"+uuid.NewString())
	if err != nil || refundOrder.OrderType != "REFUND" || refundOrder.Status != "COMPLETED" {
		t.Fatalf("RefundPaymentOrder: %+v err=%v", refundOrder, err)
	}
	bal, _ = finSvc.GetWalletBalance(ctx, p, wID)
	if bal.AvailableBalance != 100_000 {
		t.Fatalf("expected 100,000 after refund, got %d", bal.AvailableBalance)
	}

	// 5. Disbursement rejection (account ending 9999) -> automatic compensation restores balance to 100,000.
	compOrder, err := paySvc.CreateDisbursement(ctx, p, wID, payments.SandboxProviderCode, "SBXBANK", "1234569999", "Rejected Recip", 25_000, "dsb-fail-"+uuid.NewString(), "Rejected payout")
	if err != nil || compOrder.Status != "COMPENSATED" || compOrder.CompensationJournalID == "" {
		t.Fatalf("expected COMPENSATED disbursement, got %+v err=%v", compOrder, err)
	}
	bal, _ = finSvc.GetWalletBalance(ctx, p, wID)
	if bal.AvailableBalance != 100_000 {
		t.Fatalf("expected 100,000 after compensation, got %d", bal.AvailableBalance)
	}

	// 6. Disbursement timeout (ending 0000 -> sandbox marks COMPLETED) + Bill timeout (ending 0000 -> sandbox marks FAILED).
	unkDsb, err := paySvc.CreateDisbursement(ctx, p, wID, payments.SandboxProviderCode, "SBXBANK", "1234560000", "Timeout Recip", 20_000, "dsb-unk-"+uuid.NewString(), "Timeout payout")
	if err != nil || unkDsb.Status != "UNKNOWN" {
		t.Fatalf("expected UNKNOWN on timeout disbursement, got %+v err=%v", unkDsb, err)
	}
	unkBill, err := paySvc.CreateBillPayment(ctx, p, wID, payments.SandboxProviderCode, "PLN", "9988770000", 10_000, "bill-unk-"+uuid.NewString(), "Timeout bill")
	if err != nil || unkBill.Status != "UNKNOWN" {
		t.Fatalf("expected UNKNOWN on timeout bill, got %+v err=%v", unkBill, err)
	}
	// Balance is currently 70,000 (100k - 20k - 10k in clearing).

	// 7. Provider Reconciliation resolves both UNKNOWN orders:
	//    - unkDsb -> COMPLETED (20k stays disbursed)
	//    - unkBill -> COMPENSATED (10k returned to wallet -> balance becomes 80,000)
	recon, err := paySvc.ReconcileProvider(ctx, p, payments.SandboxProviderCode)
	if err != nil || recon.ResolvedUnknownCount != 2 {
		t.Fatalf("ReconcileProvider: %+v err=%v", recon, err)
	}
	bal, _ = finSvc.GetWalletBalance(ctx, p, wID)
	if bal.AvailableBalance != 80_000 || !bal.Reconciled {
		t.Fatalf("expected reconciled balance 80,000 after reconciliation, got %+v", bal)
	}

	// 8. Dead-letter queue: unmatched providerReference webhook routes to payments.dead_letter_events.
	dlqRes, err := sendSignedWebhook("evt-unknown-ref", "SBX-NONEXISTENT-999", "PAYMENT_SUCCEEDED", 1_000)
	if err != nil || dlqRes.Status != "DEAD_LETTERED" {
		t.Fatalf("expected DEAD_LETTERED, got %+v err=%v", dlqRes, err)
	}
	var dlqCount int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM payments.dead_letter_events WHERE source_type = 'WEBHOOK_CALLBACK'`).Scan(&dlqCount)
	if dlqCount != 1 {
		t.Fatalf("expected 1 DLQ row, got %d", dlqCount)
	}

	// 9. Verify global ledger trial balance & projection parity.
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
