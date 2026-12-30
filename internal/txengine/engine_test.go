package txengine_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/financial"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

func openEngineTestPool(t *testing.T) (*pgxpool.Pool, *financial.Service, *txengine.Engine) {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL transaction engine tests")
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing to run tests against non-test database %q", dbName)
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

	cleanTables(t, ctx, pool)

	finSvc, err := financial.NewService(pool, nil)
	if err != nil {
		t.Fatalf("financial.NewService: %v", err)
	}
	engine, err := txengine.NewEngine(pool, nil)
	if err != nil {
		t.Fatalf("txengine.NewEngine: %v", err)
	}
	return pool, finSvc, engine
}

func cleanTables(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	stmts := []string{
		`ALTER TABLE transactions.transaction_state_history DISABLE TRIGGER transaction_state_history_immutable`,
		`DELETE FROM transactions.transaction_state_history`,
		`DELETE FROM transactions.transactions`,
		`ALTER TABLE transactions.transaction_state_history ENABLE TRIGGER transaction_state_history_immutable`,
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
			t.Fatalf("cleanTables (%s): %v", q, err)
		}
	}
}

func newPrincipal(t *testing.T, ctx context.Context, pool *pgxpool.Pool) identity.Principal {
	t.Helper()
	var id string
	err := pool.QueryRow(ctx, `INSERT INTO identity.users (email, status) VALUES ($1, 'active') RETURNING id::text`,
		fmt.Sprintf("txe-%s@example.test", uuid.NewString())).Scan(&id)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return identity.Principal{UserID: id}
}

func assertLedgerAndTxInvariants(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	// 1. Every COMPLETED transaction has a posted journal; every REVERSED has a reversal journal.
	var badTx int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM transactions.transactions
		WHERE (status = 'COMPLETED' AND journal_id IS NULL)
		   OR (status = 'REVERSED' AND reversal_journal_id IS NULL)`).Scan(&badTx); err != nil {
		t.Fatalf("invariant check (tx journals): %v", err)
	}
	if badTx != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d transactions missing required journal link", badTx)
	}

	// 2. Global trial balance per currency.
	var unbalanced int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM (
			SELECT currency FROM ledger.journal_entries GROUP BY currency
			HAVING SUM(CASE WHEN side='DEBIT' THEN amount ELSE 0 END)
			    <> SUM(CASE WHEN side='CREDIT' THEN amount ELSE 0 END)
		) x`).Scan(&unbalanced); err != nil {
		t.Fatalf("invariant check (trial balance): %v", err)
	}
	if unbalanced != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d currencies failed trial balance", unbalanced)
	}

	// 3. Projection parity with ledger entries.
	var drifted int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM ledger.balance_projections bp
		LEFT JOIN (
			SELECT je.ledger_account_id,
			       COALESCE(SUM(CASE WHEN je.side = la.normal_balance THEN je.amount ELSE -je.amount END), 0) AS derived
			FROM ledger.journal_entries je
			JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
			GROUP BY je.ledger_account_id
		) d ON d.ledger_account_id = bp.ledger_account_id
		WHERE bp.posted_balance <> COALESCE(d.derived, 0)
		   OR bp.available_balance <> COALESCE(d.derived, 0)`).Scan(&drifted); err != nil {
		t.Fatalf("invariant check (projection parity): %v", err)
	}
	if drifted != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d projections drifted from ledger", drifted)
	}

	// 4. Zero negative balances on non-negative accounts.
	var neg int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM ledger.balance_projections
		WHERE allow_negative = false AND (posted_balance < 0 OR available_balance < 0)`).Scan(&neg); err != nil {
		t.Fatalf("invariant check (non-negative): %v", err)
	}
	if neg != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d non-negative accounts went negative", neg)
	}
}

type memorySink struct {
	mu      sync.Mutex
	seen    map[string]int
	failIDs map[int64]int
}

func (m *memorySink) Publish(_ context.Context, evt txengine.OutboxEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failIDs != nil && m.failIDs[evt.ID] > 0 {
		m.failIDs[evt.ID]--
		return errors.New("simulated broker error")
	}
	if m.seen == nil {
		m.seen = make(map[string]int)
	}
	m.seen[evt.EventID]++
	return nil
}

func TestTransferLifecycleWithFeesPendingReversalStatementsAndOutbox(t *testing.T) {
	pool, finSvc, engine := openEngineTestPool(t)
	ctx := context.Background()
	maker := newPrincipal(t, ctx, pool)
	checker := newPrincipal(t, ctx, pool)

	accA, err := finSvc.CreateAccount(ctx, maker, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount A: %v", err)
	}
	accB, err := finSvc.CreateAccount(ctx, checker, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount B: %v", err)
	}
	wA := accA.Wallets[0].ID
	wB := accB.Wallets[0].ID

	if _, err := finSvc.FundWallet(ctx, maker, wA, 500_000, "seed-p5-"+uuid.NewString(), "Seed 500k"); err != nil {
		t.Fatalf("FundWallet: %v", err)
	}

	// 1. Immediate INSTANT_FEE_TRANSFER (50,000 + 2,500 IDR fee = 52,500 total debit).
	tx1, err := engine.CreateInternalTransfer(ctx, maker, txengine.CreateTransferRequest{
		TransactionType:     txengine.TypeInstantFeeTransfer,
		SourceWalletID:      wA,
		DestinationWalletID: wB,
		Amount:              50_000,
		Description:         "Instant transfer with fee",
		IdempotencyKey:      "tx1-" + uuid.NewString(),
	})
	if err != nil {
		t.Fatalf("CreateInternalTransfer: %v", err)
	}
	if tx1.Status != txengine.StatusCompleted || tx1.FeeAmount != 2_500 || tx1.TotalDebitAmount != 52_500 || tx1.JournalID == "" {
		t.Fatalf("unexpected tx1: %+v", tx1)
	}

	// Verify full state history: CREATED -> VALIDATING -> PROCESSING -> COMPLETED.
	loaded1, err := engine.GetTransaction(ctx, maker, tx1.ID)
	if err != nil {
		t.Fatalf("GetTransaction: %v", err)
	}
	wantStates := []string{txengine.StatusCreated, txengine.StatusValidating, txengine.StatusProcessing, txengine.StatusCompleted}
	if len(loaded1.StateHistory) != len(wantStates) {
		t.Fatalf("state history len=%d want=%d: %+v", len(loaded1.StateHistory), len(wantStates), loaded1.StateHistory)
	}
	for i, st := range wantStates {
		if loaded1.StateHistory[i].ToStatus != st {
			t.Fatalf("history[%d]=%s want=%s", i, loaded1.StateHistory[i].ToStatus, st)
		}
	}

	// Verify balances: A = 447,500; B = 50,000; SYS-4100-IDR = 2,500.
	balA, _ := finSvc.GetWalletBalance(ctx, maker, wA)
	balB, _ := finSvc.GetWalletBalance(ctx, checker, wB)
	var feeBal int64
	_ = pool.QueryRow(ctx, `SELECT bp.posted_balance FROM ledger.balance_projections bp JOIN ledger.ledger_accounts la ON la.id=bp.ledger_account_id WHERE la.code='SYS-4100-IDR'`).Scan(&feeBal)
	if balA.AvailableBalance != 447_500 || balB.AvailableBalance != 50_000 || feeBal != 2_500 {
		t.Fatalf("balances after fee transfer: A=%d B=%d fee=%d", balA.AvailableBalance, balB.AvailableBalance, feeBal)
	}

	// 2. Pending transfer requiring maker-checker authorization.
	txPending, err := engine.CreateInternalTransfer(ctx, maker, txengine.CreateTransferRequest{
		TransactionType:      txengine.TypeInternalTransfer,
		SourceWalletID:       wA,
		DestinationWalletID:  wB,
		Amount:               25_000,
		Description:          "High-value transfer pending approval",
		IdempotencyKey:       "tx-pend-" + uuid.NewString(),
		RequireAuthorization: true,
	})
	if err != nil || txPending.Status != txengine.StatusPending || txPending.JournalID != "" {
		t.Fatalf("expected PENDING without journal: %+v err=%v", txPending, err)
	}

	// Maker cannot self-authorize.
	if _, err := engine.AuthorizeTransaction(ctx, maker, txPending.ID, "self-auth-"+uuid.NewString()); !errors.Is(err, txengine.ErrMakerCheckerConflict) {
		t.Fatalf("expected ErrMakerCheckerConflict, got %v", err)
	}
	// Distinct checker authorizes -> COMPLETED.
	txAuth, err := engine.AuthorizeTransaction(ctx, checker, txPending.ID, "auth-"+uuid.NewString())
	if err != nil || txAuth.Status != txengine.StatusCompleted || txAuth.JournalID == "" {
		t.Fatalf("AuthorizeTransaction failed: %+v err=%v", txAuth, err)
	}

	// 3. Reversal of fee-bearing tx1 restores principal AND fee cleanly.
	txRev, err := engine.ReverseTransaction(ctx, checker, tx1.ID, "Customer refund", "rev-tx1-"+uuid.NewString())
	if err != nil || txRev.Status != txengine.StatusReversed || txRev.ReversalJournalID == "" {
		t.Fatalf("ReverseTransaction failed: %+v err=%v", txRev, err)
	}
	if _, err := engine.ReverseTransaction(ctx, checker, tx1.ID, "Double reverse", "rev2-tx1-"+uuid.NewString()); !errors.Is(err, txengine.ErrAlreadyReversed) {
		t.Fatalf("expected ErrAlreadyReversed, got %v", err)
	}
	balAAfter, _ := finSvc.GetWalletBalance(ctx, maker, wA)
	balBAfter, _ := finSvc.GetWalletBalance(ctx, checker, wB)
	_ = pool.QueryRow(ctx, `SELECT bp.posted_balance FROM ledger.balance_projections bp JOIN ledger.ledger_accounts la ON la.id=bp.ledger_account_id WHERE la.code='SYS-4100-IDR'`).Scan(&feeBal)
	if balAAfter.AvailableBalance != 475_000 || balBAfter.AvailableBalance != 25_000 || feeBal != 0 {
		t.Fatalf("balances after reversal: A=%d B=%d fee=%d (want 475000/25000/0)", balAAfter.AvailableBalance, balBAfter.AvailableBalance, feeBal)
	}

	// 4. Cancel and UNKNOWN -> FAILED workflows.
	txCancelMe, err := engine.CreateInternalTransfer(ctx, maker, txengine.CreateTransferRequest{
		SourceWalletID:       wA,
		DestinationWalletID:  wB,
		Amount:               10_000,
		IdempotencyKey:       "tx-cancel-" + uuid.NewString(),
		RequireAuthorization: true,
	})
	if err != nil {
		t.Fatalf("create cancelable pending tx: %v", err)
	}
	txCancelled, err := engine.CancelTransaction(ctx, maker, txCancelMe.ID, "User changed mind")
	if err != nil || txCancelled.Status != txengine.StatusCancelled {
		t.Fatalf("CancelTransaction: %+v err=%v", txCancelled, err)
	}

	txUnk, err := engine.CreateInternalTransfer(ctx, maker, txengine.CreateTransferRequest{
		SourceWalletID:       wA,
		DestinationWalletID:  wB,
		Amount:               10_000,
		IdempotencyKey:       "tx-unk-" + uuid.NewString(),
		RequireAuthorization: true,
	})
	if err != nil {
		t.Fatalf("create unknown test tx: %v", err)
	}
	if _, err := engine.MarkUnknown(ctx, checker, txUnk.ID, "Upstream timeout"); err != nil {
		t.Fatalf("MarkUnknown: %v", err)
	}
	txFailed, err := engine.ResolveUnknownFailed(ctx, checker, txUnk.ID, "TIMEOUT_NO_POSTING", "Verified no ledger entry posted")
	if err != nil || txFailed.Status != txengine.StatusFailed {
		t.Fatalf("ResolveUnknownFailed: %+v err=%v", txFailed, err)
	}

	// 5. DB trigger enforcement on invalid transition and immutable state history.
	if _, err := pool.Exec(ctx, `UPDATE transactions.transactions SET status = 'PENDING' WHERE id = $1::uuid`, txFailed.ID); err == nil {
		t.Fatalf("DB trigger failed to block invalid transition FAILED -> PENDING")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM transactions.transaction_state_history WHERE transaction_id = $1::uuid`, tx1.ID); err == nil {
		t.Fatalf("DB trigger failed to block DELETE on transaction_state_history")
	}

	// 6. Transaction history & statements.
	hist, err := engine.ListTransactions(ctx, maker, txengine.HistoryFilter{WalletID: wA})
	if err != nil || len(hist) != 4 {
		t.Fatalf("ListTransactions: len=%d err=%v (want 4)", len(hist), err)
	}
	stmt, err := engine.GetTransactionStatement(ctx, maker, wA, time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(time.Minute))
	if err != nil || stmt.ClosingBalance != 475_000 || stmt.TotalFees != 2_500 || len(stmt.Items) != 2 {
		t.Fatalf("GetTransactionStatement: %+v err=%v", stmt, err)
	}

	// 7. Outbox publishing via FOR UPDATE SKIP LOCKED.
	sink := &memorySink{}
	res, err := engine.PublishPendingOutbox(ctx, sink, 100, 3)
	if err != nil || res.Published == 0 || res.Failed != 0 {
		t.Fatalf("PublishPendingOutbox: %+v err=%v", res, err)
	}

	assertLedgerAndTxInvariants(t, ctx, pool)
}

func TestConcurrencyTxEngineTransfersAuthCancelAndOutboxWorkers(t *testing.T) {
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

	if _, err := finSvc.FundWallet(ctx, userA, wA, 500_000, "conc-seed-a-"+uuid.NewString(), "Seed A"); err != nil {
		t.Fatalf("Fund A: %v", err)
	}
	if _, err := finSvc.FundWallet(ctx, userB, wB, 500_000, "conc-seed-b-"+uuid.NewString(), "Seed B"); err != nil {
		t.Fatalf("Fund B: %v", err)
	}

	// Part 1: 40 concurrent opposing fee-bearing transfers (20 A->B, 20 B->A, 2,500 fee each).
	start := make(chan struct{})
	var wg sync.WaitGroup
	var errCount atomic.Int64
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := engine.CreateInternalTransfer(ctx, userA, txengine.CreateTransferRequest{
				TransactionType:     txengine.TypeInstantFeeTransfer,
				SourceWalletID:      wA,
				DestinationWalletID: wB,
				Amount:              10_000,
				IdempotencyKey:      fmt.Sprintf("ab-%d-%s", idx, uuid.NewString()),
			})
			if err != nil {
				errCount.Add(1)
				t.Errorf("A->B %d failed: %v", idx, err)
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := engine.CreateInternalTransfer(ctx, userB, txengine.CreateTransferRequest{
				TransactionType:     txengine.TypeInstantFeeTransfer,
				SourceWalletID:      wB,
				DestinationWalletID: wA,
				Amount:              10_000,
				IdempotencyKey:      fmt.Sprintf("ba-%d-%s", idx, uuid.NewString()),
			})
			if err != nil {
				errCount.Add(1)
				t.Errorf("B->A %d failed: %v", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("expected 0 errors in opposing fee transfers, got %d", errCount.Load())
	}
	balA, _ := finSvc.GetWalletBalance(ctx, userA, wA)
	balB, _ := finSvc.GetWalletBalance(ctx, userB, wB)
	var feeBal int64
	_ = pool.QueryRow(ctx, `SELECT bp.posted_balance FROM ledger.balance_projections bp JOIN ledger.ledger_accounts la ON la.id=bp.ledger_account_id WHERE la.code='SYS-4100-IDR'`).Scan(&feeBal)
	if balA.AvailableBalance+balB.AvailableBalance+feeBal != 1_000_000 || feeBal != 40*2_500 {
		t.Fatalf("conservation mismatch: A=%d B=%d fee=%d", balA.AvailableBalance, balB.AvailableBalance, feeBal)
	}

	// Part 2: Race AuthorizeTransaction vs CancelTransaction on the SAME PENDING transaction.
	pending, err := engine.CreateInternalTransfer(ctx, userA, txengine.CreateTransferRequest{
		SourceWalletID:       wA,
		DestinationWalletID:  wB,
		Amount:               5_000,
		IdempotencyKey:       "race-pend-" + uuid.NewString(),
		RequireAuthorization: true,
	})
	if err != nil {
		t.Fatalf("create pending tx: %v", err)
	}

	var wins atomic.Int64
	raceStart := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			<-raceStart
			if _, err := engine.AuthorizeTransaction(ctx, userB, pending.ID, fmt.Sprintf("ra-%d-%s", idx, uuid.NewString())); err == nil {
				wins.Add(1)
			}
		}(i)
		go func() {
			defer wg.Done()
			<-raceStart
			if _, err := engine.CancelTransaction(ctx, userA, pending.ID, "Race cancel"); err == nil {
				wins.Add(1)
			}
		}()
	}
	close(raceStart)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 winner between concurrent authorize/cancel, got %d", wins.Load())
	}

	// Part 3: 10 concurrent outbox relay workers must deliver every pending event exactly once.
	sink := &memorySink{}
	outboxStart := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-outboxStart
			for {
				res, err := engine.PublishPendingOutbox(ctx, sink, 10, 3)
				if err != nil {
					t.Errorf("PublishPendingOutbox: %v", err)
					return
				}
				if res.Claimed == 0 {
					return
				}
			}
		}()
	}
	close(outboxStart)
	wg.Wait()

	for evtID, count := range sink.seen {
		if count != 1 {
			t.Fatalf("outbox event %s delivered %d times (want exactly 1)", evtID, count)
		}
	}

	assertLedgerAndTxInvariants(t, ctx, pool)
}
