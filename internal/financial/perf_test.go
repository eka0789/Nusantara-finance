package financial_test

import (
	"context"
	"fmt"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nusantara-finance/nusantara-finance/internal/financial"
)

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

// TestPerformanceLoadStressSoak runs local development Load, Stress, and Soak
// profiles against PostgreSQL 16 when RUN_PERF_TESTS=1 is set, reporting real
// measured throughput, error rate, and p50/p95/p99 transaction latencies, and
// verifying all double-entry financial invariants after every profile.
// NOTE: Local container benchmarks are NOT evidence of national-scale readiness.
func TestPerformanceLoadStressSoak(t *testing.T) {
	if os.Getenv("RUN_PERF_TESTS") != "1" {
		t.Skip("set RUN_PERF_TESTS=1 to run local Load, Stress, and Soak tests")
	}
	pool, svc := openTestPool(t)
	ctx := context.Background()
	p := createTestPrincipal(t, ctx, pool)

	const numWallets = 8
	wallets := make([]string, numWallets)
	for i := 0; i < numWallets; i++ {
		acc, err := svc.CreateAccount(ctx, p, financial.AccountTypePersonal, "IDR")
		if err != nil {
			t.Fatalf("CreateAccount[%d]: %v", i, err)
		}
		wallets[i] = acc.Wallets[0].ID
		if _, err := svc.FundWallet(ctx, p, wallets[i], 100_000_000, fmt.Sprintf("perf-seed-%d-%s", i, uuid.NewString()), "Perf seed"); err != nil {
			t.Fatalf("FundWallet[%d]: %v", i, err)
		}
	}

	runProfile := func(name string, workers int, duration time.Duration) {
		var mu sync.Mutex
		var latencies []time.Duration
		var okCount, errCount atomic.Int64

		deadline := time.Now().Add(duration)
		start := time.Now()
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				iter := 0
				for time.Now().Before(deadline) {
					src := wallets[(workerID+iter)%numWallets]
					dst := wallets[(workerID+iter+1)%numWallets]
					iter++
					t0 := time.Now()
					_, err := svc.Transfer(ctx, p, src, dst, 1_000, fmt.Sprintf("%s-%d-%d-%s", name, workerID, iter, uuid.NewString()), name)
					dur := time.Since(t0)
					if err != nil {
						errCount.Add(1)
					} else {
						okCount.Add(1)
						mu.Lock()
						latencies = append(latencies, dur)
						mu.Unlock()
					}
				}
			}(w)
		}
		wg.Wait()
		elapsed := time.Since(start)

		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		total := okCount.Load() + errCount.Load()
		tps := float64(okCount.Load()) / elapsed.Seconds()
		errRate := 0.0
		if total > 0 {
			errRate = float64(errCount.Load()) / float64(total) * 100
		}
		t.Logf("PERF_RESULT profile=%s workers=%d elapsed=%s total=%d ok=%d err=%d err_rate=%.2f%% tps=%.1f p50=%s p95=%s p99=%s",
			name, workers, elapsed.Round(time.Millisecond), total, okCount.Load(), errCount.Load(), errRate, tps,
			percentile(latencies, 0.50).Round(time.Microsecond),
			percentile(latencies, 0.95).Round(time.Microsecond),
			percentile(latencies, 0.99).Round(time.Microsecond),
		)
		if errCount.Load() != 0 {
			t.Fatalf("%s profile had %d errors", name, errCount.Load())
		}
		assertFinancialInvariants(t, ctx, pool)
	}

	// 1. Load test: steady 8 concurrent workers for 5 seconds.
	runProfile("LOAD", 8, 5*time.Second)
	// 2. Stress test: high-contention 32 concurrent workers for 5 seconds.
	runProfile("STRESS", 32, 5*time.Second)
	// 3. Soak test: sustained 12 concurrent workers for 15 seconds.
	runProfile("SOAK", 12, 15*time.Second)
}
