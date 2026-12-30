package txengine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/nusantara-finance/nusantara-finance/internal/financial"
	"github.com/nusantara-finance/nusantara-finance/internal/money"
	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

type toggleSink struct {
	fail      bool
	published int
}

func (s *toggleSink) Publish(_ context.Context, _ txengine.OutboxEvent) error {
	if s.fail {
		return errors.New("kafka broker unavailable")
	}
	s.published++
	return nil
}

// Audit Regression: Scenario D (Kafka unavailable after DB commit), Scenario I (frozen transfer), and BPS overflow safety.
func TestAuditScenarios_D_I_AndFeeOverflow(t *testing.T) {
	// 1. Overflow-safe BPS fee calculation check: 1<<60 * 10000 would wrap uint64 without 128-bit math.
	fee, err := txengine.CalculateFee(1<<60, txengine.FeeSchedule{FeeMode: txengine.FeeModeBPS, BPS: 10000})
	if err != nil || fee != 1<<60 {
		t.Fatalf("CalculateFee 128-bit non-wrap: got fee=%d err=%v want %d", fee, err, int64(1<<60))
	}
	if _, err := txengine.CalculateFee((1<<62)+1, txengine.FeeSchedule{FeeMode: txengine.FeeModeBPS, BPS: 10000}); !errors.Is(err, money.ErrOverflow) {
		t.Fatalf("CalculateFee overflow bound: expected money.ErrOverflow, got %v", err)
	}

	pool, finSvc, engine := openEngineTestPool(t)
	ctx := context.Background()
	userA := newPrincipal(t, ctx, pool)
	userB := newPrincipal(t, ctx, pool)

	accA, err := finSvc.CreateAccount(ctx, userA, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount A: %v", err)
	}
	accB, err := finSvc.CreateAccount(ctx, userB, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount B: %v", err)
	}
	wA := accA.Wallets[0].ID
	wB := accB.Wallets[0].ID

	if _, err := finSvc.FundWallet(ctx, userA, wA, 300_000, "tx-audit-seed-"+uuid.NewString(), "Seed"); err != nil {
		t.Fatalf("FundWallet: %v", err)
	}

	// Scenario D: DB commit succeeds, then Kafka sink is unavailable.
	tx, err := engine.CreateInternalTransfer(ctx, userA, txengine.CreateTransferRequest{
		SourceWalletID:      wA,
		DestinationWalletID: wB,
		Amount:              25_000,
		IdempotencyKey:      "tx-audit-d-" + uuid.NewString(),
		Description:         "Transfer before Kafka outage",
	})
	if err != nil || tx.Status != txengine.StatusCompleted {
		t.Fatalf("Scenario D transfer commit failed: %+v err=%v", tx, err)
	}

	// Broker down: PublishPendingOutbox fails delivery, keeps events PENDING with retry backoff, financial state intact.
	sink := &toggleSink{fail: true}
	res1, err := engine.PublishPendingOutbox(ctx, sink, 50, 5)
	if err != nil {
		t.Fatalf("PublishPendingOutbox during outage returned error: %v", err)
	}
	if res1.Published != 0 || sink.published != 0 || res1.Failed == 0 {
		t.Fatalf("expected 0 published and >0 failed while broker down, got %+v published=%d", res1, sink.published)
	}

	// Reset available_at to simulate backoff elapsed and recover broker -> events publish cleanly.
	if _, err := pool.Exec(ctx, `UPDATE platform.outbox_events SET available_at = now() - interval '1 second' WHERE status = 'PENDING'`); err != nil {
		t.Fatalf("reset outbox backoff: %v", err)
	}
	sink.fail = false
	res2, err := engine.PublishPendingOutbox(ctx, sink, 50, 5)
	if err != nil || res2.Published == 0 || sink.published == 0 {
		t.Fatalf("Scenario D recovery publish failed: res=%+v published=%d err=%v", res2, sink.published, err)
	}

	// Scenario I: Frozen account transfer rejected in txengine.
	if _, err := finSvc.FreezeAccount(ctx, userA, accA.ID, "Audit freeze"); err != nil {
		t.Fatalf("FreezeAccount: %v", err)
	}
	if _, err := engine.CreateInternalTransfer(ctx, userA, txengine.CreateTransferRequest{
		SourceWalletID:      wA,
		DestinationWalletID: wB,
		Amount:              10_000,
		IdempotencyKey:      "tx-audit-frozen-" + uuid.NewString(),
		Description:         "Should fail frozen",
	}); !errors.Is(err, txengine.ErrAccountFrozen) {
		t.Fatalf("Scenario I txengine frozen transfer: expected ErrAccountFrozen, got %v", err)
	}

	assertLedgerAndTxInvariants(t, ctx, pool)
}
