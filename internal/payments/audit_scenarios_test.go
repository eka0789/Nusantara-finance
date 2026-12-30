package payments_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/nusantara-finance/nusantara-finance/internal/financial"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/payments"
)

// Audit Regression: Scenario G (Payment succeeds externally while local confirmation/webhook is delayed).
func TestAuditScenarioG_DelayedInboundConfirmationReconciliation(t *testing.T) {
	pool, finSvc, paySvc, sandbox := openPaymentsTestPool(t)
	ctx := context.Background()

	var userID string
	if err := pool.QueryRow(ctx, `INSERT INTO identity.users (email, status) VALUES ($1, 'active') RETURNING id::text`,
		fmt.Sprintf("audit-g-%s@example.test", uuid.NewString())).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	p := identity.Principal{UserID: userID}

	acc, err := finSvc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	wID := acc.Wallets[0].ID

	// 1. Customer creates inbound QR payment (status PENDING locally).
	qrOrder, err := paySvc.CreateQRPayment(ctx, p, wID, payments.SandboxProviderCode, "DYNAMIC", "Warung Nusantara", 75_000, "audit-g-qr-"+uuid.NewString())
	if err != nil || qrOrder.Status != "PENDING" {
		t.Fatalf("CreateQRPayment: %+v err=%v", qrOrder, err)
	}

	// 2. Payment succeeds externally at provider, but webhook is lost/delayed.
	sandbox.SetStatus(qrOrder.ProviderReference, "COMPLETED", 75_000, "IDR")

	// 3. ReconcileProvider queries provider, detects COMPLETED on PENDING inbound order, and posts FUNDING journal.
	run, err := paySvc.ReconcileProvider(ctx, p, payments.SandboxProviderCode)
	if err != nil {
		t.Fatalf("ReconcileProvider: %v", err)
	}
	if run.ResolvedUnknownCount < 1 {
		t.Fatalf("Scenario G: expected at least 1 reconciled delayed inbound order, got %+v", run)
	}

	// 4. Verify order is COMPLETED and wallet balance is credited + reconciled.
	updated, err := paySvc.GetPaymentOrder(ctx, p, qrOrder.ID)
	if err != nil || updated.Status != "COMPLETED" || updated.JournalID == "" {
		t.Fatalf("Scenario G updated order: expected COMPLETED with JournalID, got %+v err=%v", updated, err)
	}
	bal, err := finSvc.GetWalletBalance(ctx, p, wID)
	if err != nil || bal.AvailableBalance != 75_000 || !bal.Reconciled {
		t.Fatalf("Scenario G wallet balance: expected 75000 reconciled, got %+v err=%v", bal, err)
	}

	// 5. Verify global double-entry balance invariant.
	var unbalanced int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM (
			SELECT currency FROM ledger.journal_entries GROUP BY currency
			HAVING SUM(CASE WHEN side='DEBIT' THEN amount ELSE 0 END) <> SUM(CASE WHEN side='CREDIT' THEN amount ELSE 0 END)
		) x`).Scan(&unbalanced); err != nil {
		t.Fatalf("check double-entry invariant: %v", err)
	}
	if unbalanced != 0 {
		t.Fatalf("Scenario G: %d unbalanced currencies detected", unbalanced)
	}
}
