package financial_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nusantara-finance/nusantara-finance/internal/financial"
)

func TestAccountWalletLifecycleStatementsReversalAndTriggers(t *testing.T) {
	pool, svc := openTestPool(t)
	ctx := context.Background()
	p := createTestPrincipal(t, ctx, pool)

	// 1. Create account (provisions limits + default MAIN wallet + ledger account).
	acc, err := svc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if acc.Status != financial.AccountStatusActive || len(acc.Wallets) != 1 || acc.Limits == nil {
		t.Fatalf("unexpected account state: %+v", acc)
	}
	mainWallet := acc.Wallets[0]

	// 2. Create additional SAVINGS wallet under the same account.
	savings, err := svc.CreateWallet(ctx, p, acc.ID, financial.WalletTypeSavings, "IDR")
	if err != nil {
		t.Fatalf("CreateWallet(SAVINGS): %v", err)
	}

	// 3. Fund MAIN wallet with 100,000 IDR.
	fundJrn, err := svc.FundWallet(ctx, p, mainWallet.ID, 100_000, "fund-"+uuid.NewString(), "Initial deposit")
	if err != nil {
		t.Fatalf("FundWallet: %v", err)
	}

	bal, err := svc.GetWalletBalance(ctx, p, mainWallet.ID)
	if err != nil || bal.AvailableBalance != 100_000 || bal.LedgerDerivedBalance != 100_000 || !bal.Reconciled {
		t.Fatalf("unexpected wallet balance: %+v err=%v", bal, err)
	}

	// 4. Transfer 35,000 IDR from MAIN to SAVINGS.
	tr, err := svc.Transfer(ctx, p, mainWallet.ID, savings.ID, 35_000, "trf-"+uuid.NewString(), "Move to savings")
	if err != nil {
		t.Fatalf("Transfer: %v", err)
	}

	// 5. Update limits and verify limit enforcement.
	_, err = svc.UpdateAccountLimits(ctx, p, acc.ID, financial.AccountLimits{
		SingleDebitLimit:  10_000,
		DailyDebitLimit:   20_000,
		MonthlyDebitLimit: 50_000,
		DailyCreditLimit:  500_000,
		MaxBalanceLimit:   1_000_000,
	})
	if err != nil {
		t.Fatalf("UpdateAccountLimits: %v", err)
	}
	if _, err := svc.DebitWallet(ctx, p, mainWallet.ID, 15_000, "over-lim-"+uuid.NewString(), "Exceeds single limit"); !errors.Is(err, financial.ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded, got %v", err)
	}

	// 6. Reverse the transfer journal (never mutating the original posted journal).
	revJrn, err := svc.ReverseJournal(ctx, p, tr.JournalID, "Customer requested reversal", "rev-"+uuid.NewString())
	if err != nil {
		t.Fatalf("ReverseJournal: %v", err)
	}
	if revJrn.ReversalOfID != tr.JournalID {
		t.Fatalf("expected reversalOfId=%s, got %s", tr.JournalID, revJrn.ReversalOfID)
	}
	// Double reversal must be rejected.
	if _, err := svc.ReverseJournal(ctx, p, tr.JournalID, "Duplicate reversal", "rev2-"+uuid.NewString()); !errors.Is(err, financial.ErrAlreadyReversed) {
		t.Fatalf("expected ErrAlreadyReversed, got %v", err)
	}

	mainBalAfterRev, _ := svc.GetWalletBalance(ctx, p, mainWallet.ID)
	savBalAfterRev, _ := svc.GetWalletBalance(ctx, p, savings.ID)
	if mainBalAfterRev.AvailableBalance != 100_000 || savBalAfterRev.AvailableBalance != 0 {
		t.Fatalf("balances after reversal: main=%d savings=%d", mainBalAfterRev.AvailableBalance, savBalAfterRev.AvailableBalance)
	}

	// 7. Account statement verification.
	stmt, err := svc.GetAccountStatement(ctx, p, acc.ID, mainWallet.ID, time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatalf("GetAccountStatement: %v", err)
	}
	if stmt.OpeningBalance != 0 || stmt.ClosingBalance != 100_000 || len(stmt.Entries) != 3 {
		t.Fatalf("unexpected statement: opening=%d closing=%d entries=%d", stmt.OpeningBalance, stmt.ClosingBalance, len(stmt.Entries))
	}

	// 8. Freeze and Unfreeze workflow.
	if _, err := svc.FreezeAccount(ctx, p, acc.ID, "Compliance review"); err != nil {
		t.Fatalf("FreezeAccount: %v", err)
	}
	if _, err := svc.DebitWallet(ctx, p, mainWallet.ID, 1_000, "frozen-debit-"+uuid.NewString(), "Should fail"); !errors.Is(err, financial.ErrAccountFrozen) {
		t.Fatalf("expected ErrAccountFrozen, got %v", err)
	}
	if _, err := svc.UnfreezeAccount(ctx, p, acc.ID, "Review cleared"); err != nil {
		t.Fatalf("UnfreezeAccount: %v", err)
	}

	// 9. Database-level immutability & balance-guard triggers.
	if _, err := pool.Exec(ctx, `UPDATE ledger.journal_transactions SET description = 'tampered' WHERE id = $1::uuid`, fundJrn.ID); err == nil {
		t.Fatalf("PostgreSQL trigger failed to block UPDATE on ledger.journal_transactions")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM ledger.journal_entries WHERE journal_id = $1::uuid`, fundJrn.ID); err == nil {
		t.Fatalf("PostgreSQL trigger failed to block DELETE on ledger.journal_entries")
	}
	if _, err := pool.Exec(ctx, `UPDATE ledger.balance_projections SET available_balance = 999999999 WHERE ledger_account_id = $1::uuid`, mainWallet.LedgerAccountID); err == nil {
		t.Fatalf("PostgreSQL trigger failed to block unbacked UPDATE on ledger.balance_projections")
	}

	// 10. Closure workflow: non-zero balance must be rejected; zero balance closes cleanly.
	if _, err := svc.RequestAccountClosure(ctx, p, acc.ID, "User requested closure"); err != nil {
		t.Fatalf("RequestAccountClosure: %v", err)
	}
	if _, err := svc.CompleteAccountClosure(ctx, p, acc.ID); !errors.Is(err, financial.ErrNonZeroBalance) {
		t.Fatalf("expected ErrNonZeroBalance when closing funded account, got %v", err)
	}

	// Re-activate temporarily? Or reverse the funding journal to drain to 0, then complete closure!
	if _, err := svc.ReverseJournal(ctx, p, fundJrn.ID, "Return funds prior to closure", "rev-fund-"+uuid.NewString()); err != nil {
		t.Fatalf("ReverseJournal(fund): %v", err)
	}
	closedAcc, err := svc.CompleteAccountClosure(ctx, p, acc.ID)
	if err != nil {
		t.Fatalf("CompleteAccountClosure: %v", err)
	}
	if closedAcc.Status != financial.AccountStatusClosed {
		t.Fatalf("expected CLOSED status, got %s", closedAcc.Status)
	}

	assertFinancialInvariants(t, ctx, pool)
}
