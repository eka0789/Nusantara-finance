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

// Concurrency Test 1: 100 simultaneous debit requests against a wallet with funds
// for only 50 debits. Exactly 50 must succeed, 50 must fail with ErrInsufficientFunds,
// balance must be exactly 0, and all financial invariants must hold.
func TestConcurrency100SimultaneousDebits(t *testing.T) {
	pool, svc := openTestPool(t)
	ctx := context.Background()
	p := createTestPrincipal(t, ctx, pool)

	acc, err := svc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	walletID := acc.Wallets[0].ID

	if _, err := svc.FundWallet(ctx, p, walletID, 50_000, "seed-"+uuid.NewString(), "Seed 50k"); err != nil {
		t.Fatalf("FundWallet: %v", err)
	}

	const totalRequests = 100
	const debitAmount = 1_000

	start := make(chan struct{})
	var wg sync.WaitGroup
	var succeeded, insufficient, otherErr atomic.Int64

	for i := 0; i < totalRequests; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := svc.DebitWallet(ctx, p, walletID, debitAmount, fmt.Sprintf("debit-%d-%s", idx, uuid.NewString()), "Concurrent debit")
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, financial.ErrInsufficientFunds):
				insufficient.Add(1)
			default:
				otherErr.Add(1)
				t.Errorf("debit %d unexpected error: %v", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if succeeded.Load() != 50 || insufficient.Load() != 50 || otherErr.Load() != 0 {
		t.Fatalf("100 simultaneous debits: succeeded=%d insufficient=%d other=%d (want 50/50/0)",
			succeeded.Load(), insufficient.Load(), otherErr.Load())
	}

	bal, err := svc.GetWalletBalance(ctx, p, walletID)
	if err != nil {
		t.Fatalf("GetWalletBalance: %v", err)
	}
	if bal.AvailableBalance != 0 || bal.PostedBalance != 0 || bal.LedgerDerivedBalance != 0 || !bal.Reconciled {
		t.Fatalf("unexpected final balance: %+v", bal)
	}

	assertFinancialInvariants(t, ctx, pool)
}

// Concurrency Test 2: Multiple concurrent bidirectional and cyclic transfers
// across 4 wallets. Deterministic row-lock ordering must prevent deadlocks,
// conserve total system money, and preserve projection parity.
func TestConcurrencyMultipleTransfers(t *testing.T) {
	pool, svc := openTestPool(t)
	ctx := context.Background()
	p := createTestPrincipal(t, ctx, pool)

	const numWallets = 4
	const initialEach = int64(100_000)
	wallets := make([]string, numWallets)
	for i := 0; i < numWallets; i++ {
		acc, err := svc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
		if err != nil {
			t.Fatalf("CreateAccount[%d]: %v", i, err)
		}
		wallets[i] = acc.Wallets[0].ID
		if _, err := svc.FundWallet(ctx, p, wallets[i], initialEach, fmt.Sprintf("fund-%d-%s", i, uuid.NewString()), "Seed"); err != nil {
			t.Fatalf("FundWallet[%d]: %v", i, err)
		}
	}

	pairs := [][2]int{
		{0, 1}, {1, 0},
		{2, 3}, {3, 2},
		{0, 2}, {2, 0},
		{1, 3}, {3, 1},
		{0, 3}, {3, 0},
		{1, 2}, {2, 1},
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	var errCount atomic.Int64

	// 5 rounds x 12 directional pairs = 60 simultaneous opposing transfers.
	for round := 0; round < 5; round++ {
		for idx, pair := range pairs {
			wg.Add(1)
			go func(r, i int, from, to string) {
				defer wg.Done()
				<-start
				_, err := svc.Transfer(ctx, p, from, to, 1_500, fmt.Sprintf("trf-%d-%d-%s", r, i, uuid.NewString()), "Bidirectional concurrent transfer")
				if err != nil {
					errCount.Add(1)
					t.Errorf("transfer round=%d pair=%d failed: %v", r, i, err)
				}
			}(round, idx, wallets[pair[0]], wallets[pair[1]])
		}
	}
	close(start)
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("expected 0 errors during concurrent transfers, got %d", errCount.Load())
	}

	var totalBalance int64
	for i, wID := range wallets {
		bal, err := svc.GetWalletBalance(ctx, p, wID)
		if err != nil {
			t.Fatalf("GetWalletBalance[%d]: %v", i, err)
		}
		if !bal.Reconciled {
			t.Fatalf("wallet %d projection not reconciled: %+v", i, bal)
		}
		totalBalance += bal.AvailableBalance
	}
	if totalBalance != initialEach*numWallets {
		t.Fatalf("money conservation violated: got total=%d, want %d", totalBalance, initialEach*numWallets)
	}

	assertFinancialInvariants(t, ctx, pool)
}

// Concurrency Test 3: 25 concurrent requests sharing the exact same idempotency
// key must produce exactly one journal and one balance change, and reusing the
// key with a different payload must return ErrIdempotencyConflict.
func TestConcurrencyDuplicateIdempotencyKeys(t *testing.T) {
	pool, svc := openTestPool(t)
	ctx := context.Background()
	p := createTestPrincipal(t, ctx, pool)

	accA, err := svc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount A: %v", err)
	}
	accB, err := svc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount B: %v", err)
	}
	wA := accA.Wallets[0].ID
	wB := accB.Wallets[0].ID

	if _, err := svc.FundWallet(ctx, p, wA, 100_000, "seed-idem-"+uuid.NewString(), "Seed A"); err != nil {
		t.Fatalf("FundWallet: %v", err)
	}

	sharedKey := "idem-shared-" + uuid.NewString()
	const callers = 25
	results := make([]financial.Transfer, callers)
	errs := make([]error, callers)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = svc.Transfer(ctx, p, wA, wB, 10_000, sharedKey, "Idempotent payment")
		}(i)
	}
	close(start)
	wg.Wait()

	firstID := ""
	firstJournalID := ""
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d failed: %v", i, errs[i])
		}
		if i == 0 {
			firstID = results[i].ID
			firstJournalID = results[i].JournalID
		} else if results[i].ID != firstID || results[i].JournalID != firstJournalID {
			t.Fatalf("caller %d got different transfer/journal (%s/%s vs %s/%s)",
				i, results[i].ID, results[i].JournalID, firstID, firstJournalID)
		}
	}

	balA, _ := svc.GetWalletBalance(ctx, p, wA)
	balB, _ := svc.GetWalletBalance(ctx, p, wB)
	if balA.AvailableBalance != 90_000 || balB.AvailableBalance != 10_000 {
		t.Fatalf("unexpected balances after idempotent storm: A=%d B=%d (want 90000/10000)", balA.AvailableBalance, balB.AvailableBalance)
	}

	// Reusing the same idempotency key with a different amount must fail with ErrIdempotencyConflict.
	if _, err := svc.Transfer(ctx, p, wA, wB, 20_000, sharedKey, "Idempotent payment"); !errors.Is(err, financial.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	assertFinancialInvariants(t, ctx, pool)
}

// Concurrency Test 4: Simultaneous credits and debits on the same wallet must
// produce the exact net balance with monotonic version increments and zero lost updates.
func TestConcurrencyBalanceUpdates(t *testing.T) {
	pool, svc := openTestPool(t)
	ctx := context.Background()
	p := createTestPrincipal(t, ctx, pool)

	acc, err := svc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	wID := acc.Wallets[0].ID

	if _, err := svc.FundWallet(ctx, p, wID, 100_000, "seed-bal-"+uuid.NewString(), "Seed 100k"); err != nil {
		t.Fatalf("FundWallet: %v", err)
	}
	before, err := svc.GetWalletBalance(ctx, p, wID)
	if err != nil {
		t.Fatalf("GetWalletBalance: %v", err)
	}

	const credits = 30
	const debits = 30
	start := make(chan struct{})
	var wg sync.WaitGroup
	var errCount atomic.Int64

	for i := 0; i < credits; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			if _, err := svc.FundWallet(ctx, p, wID, 2_000, fmt.Sprintf("cr-%d-%s", idx, uuid.NewString()), "Concurrent credit"); err != nil {
				errCount.Add(1)
				t.Errorf("credit %d failed: %v", idx, err)
			}
		}(i)
	}
	for i := 0; i < debits; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			if _, err := svc.DebitWallet(ctx, p, wID, 1_000, fmt.Sprintf("dr-%d-%s", idx, uuid.NewString()), "Concurrent debit"); err != nil {
				errCount.Add(1)
				t.Errorf("debit %d failed: %v", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("expected 0 errors, got %d", errCount.Load())
	}

	after, err := svc.GetWalletBalance(ctx, p, wID)
	if err != nil {
		t.Fatalf("GetWalletBalance(after): %v", err)
	}
	expected := int64(100_000 + credits*2_000 - debits*1_000)
	if after.AvailableBalance != expected || after.LedgerDerivedBalance != expected || !after.Reconciled {
		t.Fatalf("balance mismatch: got %+v, want %d", after, expected)
	}
	if after.Version != before.Version+credits+debits {
		t.Fatalf("version mismatch: got %d, want %d", after.Version, before.Version+credits+debits)
	}

	assertFinancialInvariants(t, ctx, pool)
}

// Concurrency Test 5: Simultaneous multi-leg double-entry journal postings
// across overlapping ledger accounts (Asset, Customer Liability, Fee Revenue).
func TestConcurrencySimultaneousJournalPosting(t *testing.T) {
	pool, svc := openTestPool(t)
	ctx := context.Background()
	p := createTestPrincipal(t, ctx, pool)

	assetLA, err := svc.CreateLedgerAccount(ctx, p, "TEST-ASSET-"+uuid.NewString()[:8], "1010", "Test Nostro", "USD", true)
	if err != nil {
		t.Fatalf("CreateLedgerAccount(asset): %v", err)
	}
	liabLA, err := svc.CreateLedgerAccount(ctx, p, "TEST-LIAB-"+uuid.NewString()[:8], "2100", "Test Liability", "USD", false)
	if err != nil {
		t.Fatalf("CreateLedgerAccount(liab): %v", err)
	}
	feeLA, err := svc.CreateLedgerAccount(ctx, p, "TEST-FEE-"+uuid.NewString()[:8], "4100", "Test Fee", "USD", false)
	if err != nil {
		t.Fatalf("CreateLedgerAccount(fee): %v", err)
	}

	const count = 40
	start := make(chan struct{})
	var wg sync.WaitGroup
	var errCount atomic.Int64

	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := svc.PostJournal(ctx, p, financial.PostJournalRequest{
				JournalType:    financial.JournalTypePosting,
				Currency:       "USD",
				Description:    fmt.Sprintf("Multi-leg settlement #%d", idx),
				IdempotencyKey: fmt.Sprintf("jrn-%d-%s", idx, uuid.NewString()),
				Entries: []financial.JournalEntryInput{
					{LedgerAccountID: assetLA.ID, Side: financial.SideDebit, Amount: 1050},
					{LedgerAccountID: liabLA.ID, Side: financial.SideCredit, Amount: 1000},
					{LedgerAccountID: feeLA.ID, Side: financial.SideCredit, Amount: 50},
				},
			})
			if err != nil {
				errCount.Add(1)
				t.Errorf("PostJournal %d failed: %v", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("expected 0 errors, got %d", errCount.Load())
	}

	gotAsset, _ := svc.GetLedgerAccount(ctx, p, assetLA.ID)
	gotLiab, _ := svc.GetLedgerAccount(ctx, p, liabLA.ID)
	gotFee, _ := svc.GetLedgerAccount(ctx, p, feeLA.ID)
	if gotAsset.PostedBalance != count*1050 || gotLiab.PostedBalance != count*1000 || gotFee.PostedBalance != count*50 {
		t.Fatalf("unexpected ledger balances: asset=%d liab=%d fee=%d",
			gotAsset.PostedBalance, gotLiab.PostedBalance, gotFee.PostedBalance)
	}

	assertFinancialInvariants(t, ctx, pool)
}

// Concurrency Test 6: Failed transaction rollback leaves zero partial rows in
// journals, entries, projections, idempotency records, outbox, or audit events.
func TestConcurrencyFailedTransactionRollback(t *testing.T) {
	pool, svc := openTestPool(t)
	ctx := context.Background()
	p := createTestPrincipal(t, ctx, pool)

	acc, err := svc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	wID := acc.Wallets[0].ID
	if _, err := svc.FundWallet(ctx, p, wID, 5_000, "seed-rb-"+uuid.NewString(), "Seed 5k"); err != nil {
		t.Fatalf("FundWallet: %v", err)
	}

	// Case A: Application-level failure (insufficient funds) must commit zero artifacts.
	failKey := "fail-debit-" + uuid.NewString()
	if _, err := svc.DebitWallet(ctx, p, wID, 10_000, failKey, "Overspend attempt"); !errors.Is(err, financial.ErrInsufficientFunds) {
		t.Fatalf("expected ErrInsufficientFunds, got %v", err)
	}

	var idemCount int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM platform.idempotency_records WHERE idempotency_key = $1`, failKey).Scan(&idemCount)
	if idemCount != 0 {
		t.Fatalf("failed tx left %d idempotency records", idemCount)
	}

	// Case B: Database deferred constraint violation (unbalanced journal) must roll back entire tx.
	badRef := "BAD-UNBAL-" + uuid.NewString()[:8]
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	var jID string
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger.journal_transactions (reference, journal_type, currency, status, description)
		VALUES ($1, 'POSTING', 'IDR', 'POSTED', 'Intentional unbalanced test')
		RETURNING id::text`, badRef).Scan(&jID)
	if err != nil {
		t.Fatalf("insert header: %v", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO ledger.journal_entries (journal_id, entry_index, ledger_account_id, side, amount, currency, balance_after)
		VALUES ($1::uuid, 0, $2::uuid, 'CREDIT', 1000, 'IDR', 6000)`,
		jID, acc.Wallets[0].LedgerAccountID)
	if err != nil {
		t.Fatalf("insert single entry: %v", err)
	}
	// Commit MUST fail due to deferred constraint trigger journal_transactions_balanced.
	if err := tx.Commit(ctx); err == nil {
		t.Fatalf("expected deferred constraint trigger to reject unbalanced journal on COMMIT")
	}

	var leakedJournals, leakedEntries int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM ledger.journal_transactions WHERE reference = $1`, badRef).Scan(&leakedJournals)
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM ledger.journal_entries WHERE journal_id = $1::uuid`, jID).Scan(&leakedEntries)
	if leakedJournals != 0 || leakedEntries != 0 {
		t.Fatalf("rolled-back tx leaked rows: journals=%d entries=%d", leakedJournals, leakedEntries)
	}

	bal, err := svc.GetWalletBalance(ctx, p, wID)
	if err != nil || bal.AvailableBalance != 5_000 || !bal.Reconciled {
		t.Fatalf("wallet balance corrupted after rollback: %+v err=%v", bal, err)
	}

	assertFinancialInvariants(t, ctx, pool)
}
