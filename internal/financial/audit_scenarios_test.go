package financial_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/nusantara-finance/nusantara-finance/internal/financial"
)

// Audit Regression: Scenarios A, C, H, I, J.
func TestAuditScenarios_A_C_H_I_J(t *testing.T) {
	pool, svc := openTestPool(t)
	ctx := context.Background()

	userA := createTestPrincipal(t, ctx, pool)
	userB := createTestPrincipal(t, ctx, pool)

	accA, err := svc.CreateAccount(ctx, userA, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount A: %v", err)
	}
	accB, err := svc.CreateAccount(ctx, userB, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount B: %v", err)
	}
	wA := accA.Wallets[0].ID
	wB := accB.Wallets[0].ID

	if _, err := svc.FundWallet(ctx, userA, wA, 500_000, "audit-seed-"+uuid.NewString(), "Seed A"); err != nil {
		t.Fatalf("FundWallet A: %v", err)
	}

	// Scenario A + J: User A transfers with key K; User B attempts to replay key K (IDOR check).
	sharedKey := "audit-idem-" + uuid.NewString()
	tr1, err := svc.Transfer(ctx, userA, wA, wB, 50_000, sharedKey, "Audit transfer A->B")
	if err != nil {
		t.Fatalf("Scenario A transfer: %v", err)
	}
	// Same user replays same key -> returns identical transfer without double debit.
	tr1Replay, err := svc.Transfer(ctx, userA, wA, wB, 50_000, sharedKey, "Audit transfer A->B")
	if err != nil || tr1Replay.ID != tr1.ID {
		t.Fatalf("Scenario A replay failed: got %+v err=%v want ID=%s", tr1Replay, err, tr1.ID)
	}
	// User B attempts to replay User A's idempotency key -> MUST be rejected (no cross-user cache leak).
	if _, err := svc.Transfer(ctx, userB, wA, wB, 50_000, sharedKey, "Audit transfer A->B"); !errors.Is(err, financial.ErrForbidden) {
		t.Fatalf("Scenario A+J cross-user idempotency replay: expected ErrForbidden, got %v", err)
	}

	// Scenario J: Cross-customer IDOR on Account, Wallet, Balance, Statement.
	if _, err := svc.GetAccount(ctx, userB, accA.ID); !errors.Is(err, financial.ErrForbidden) {
		t.Fatalf("Scenario J GetAccount IDOR: expected ErrForbidden, got %v", err)
	}
	if _, err := svc.GetWallet(ctx, userB, wA); !errors.Is(err, financial.ErrForbidden) {
		t.Fatalf("Scenario J GetWallet IDOR: expected ErrForbidden, got %v", err)
	}
	if _, err := svc.GetWalletBalance(ctx, userB, wA); !errors.Is(err, financial.ErrForbidden) {
		t.Fatalf("Scenario J GetWalletBalance IDOR: expected ErrForbidden, got %v", err)
	}

	// Scenario C: PostgreSQL / context failure mid-posting rolls back cleanly and allows idempotent retry.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	retryKey := "audit-ctx-fail-" + uuid.NewString()
	if _, err := svc.Transfer(canceledCtx, userA, wA, wB, 10_000, retryKey, "Canceled transfer"); err == nil {
		t.Fatalf("Scenario C: expected error on canceled context, got nil")
	}
	// Balance must be unchanged (450,000) and retry with same key must succeed cleanly.
	balA, err := svc.GetWalletBalance(ctx, userA, wA)
	if err != nil || balA.AvailableBalance != 450_000 {
		t.Fatalf("Scenario C balance after failed post: got %+v err=%v want 450000", balA, err)
	}
	if _, err := svc.Transfer(ctx, userA, wA, wB, 10_000, retryKey, "Canceled transfer"); err != nil {
		t.Fatalf("Scenario C retry after rollback failed: %v", err)
	}

	// Scenario H: Concurrent double journal reversal -> exactly 1 succeeds, 9 get ErrAlreadyReversed.
	const revGoroutines = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	var revOK, revAlready, revOther atomic.Int64
	for i := 0; i < revGoroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, rErr := svc.ReverseJournal(ctx, userA, tr1.JournalID, "Audit concurrent reversal", fmt.Sprintf("audit-rev-%d-%s", idx, uuid.NewString()))
			switch {
			case rErr == nil:
				revOK.Add(1)
			case errors.Is(rErr, financial.ErrAlreadyReversed):
				revAlready.Add(1)
			default:
				revOther.Add(1)
				t.Errorf("Scenario H goroutine %d unexpected error: %v", idx, rErr)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if revOK.Load() != 1 || revAlready.Load() != revGoroutines-1 || revOther.Load() != 0 {
		t.Fatalf("Scenario H concurrent reversal: ok=%d already=%d other=%d (want 1/%d/0)",
			revOK.Load(), revAlready.Load(), revOther.Load(), revGoroutines-1)
	}

	// Scenario I: Account frozen before transfer attempt -> rejected with ErrAccountFrozen.
	if _, err := svc.FreezeAccount(ctx, userA, accA.ID, "Suspected compromise"); err != nil {
		t.Fatalf("FreezeAccount: %v", err)
	}
	if _, err := svc.Transfer(ctx, userA, wA, wB, 5_000, "audit-frozen-"+uuid.NewString(), "Should fail frozen"); !errors.Is(err, financial.ErrAccountFrozen) {
		t.Fatalf("Scenario I frozen transfer: expected ErrAccountFrozen, got %v", err)
	}

	assertFinancialInvariants(t, ctx, pool)
}
