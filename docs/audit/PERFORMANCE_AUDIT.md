# Nusantara Finance — Independent Performance Audit

**Audit Date:** 2026-12-30  
**Scope:** Category 19 (Performance) — concurrency scaling, lock contention, latency distribution, throughput bottlenecks, and local benchmark analysis.

> **Benchmark Scope Warning:** Measured figures below are from a single-node local Docker environment (Windows host + PostgreSQL 16 + Redis 7). They identify architectural bottlenecks and verify correctness under contention; they **do not** establish national-scale production throughput.

---

## Empirical Baseline Measurements

| Profile | Workers | Duration | Total Txns | Error Rate | Throughput | p50 | p95 | p99 | Invariants |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **LOAD** | 8 | 5.055s | 609 | 0.00% | 120.5 TPS | 47.84 ms | 161.77 ms | 228.95 ms | PASS (0 drift) |
| **STRESS** | 32 | 5.440s | 569 | 0.00% | 104.6 TPS | 140.86 ms | 733.93 ms | **1,202.76 ms** | PASS (0 drift) |
| **SOAK** | 12 | 15.164s | 1,611 | 0.00% | 106.2 TPS | 62.01 ms | 298.48 ms | 428.06 ms | PASS (0 drift) |
| **API `/health/ready`** | 1 | 50 probes | 50 | 0.00% | — | 40.44 ms | 99.98 ms | 472.76 ms | 50/50 HTTP 200 |

- **PostgreSQL Buffer Cache Hit Ratio:** **99.93%** (`blks_hit=3,063,292`, `blks_read=2,230`).

---

## Performance Findings

### [HIGH] PERF-01 — Hot System Account Row Lock Contention (`SYS-1010-IDR` & `SYS-4100-IDR`)
- **Affected Files:** `internal/financial/transfers.go:236,319`, `internal/txengine/engine.go:256,294`, `internal/merchant/service.go:318-330`, `internal/merchant/settlement.go:235`
- **Root Cause:** Every concurrent funding, withdrawal, merchant collection, settlement, or fee-bearing transfer in IDR acquires an exclusive `FOR UPDATE` row lock on the single `ledger.balance_projections` row for `SYS-1010-IDR` and/or `SYS-4100-IDR`.
- **Empirical Evidence:** Increasing concurrency 4× from 8 workers (`LOAD`: 120.5 TPS, p99 228.95ms) to 32 workers (`STRESS`: 104.6 TPS, p99 **1,202.76ms**) caused throughput to *decrease* by 13% while p99 latency increased **5.25×** due to row-lock serialization.
- **Business Impact:** Platform-wide throughput per currency hits a hard ceiling regardless of horizontal API scaling or PostgreSQL CPU cores.
- **Proposed Fix:** Shard hot system accounts (`SYS-1010-IDR-00..15`, `SYS-4100-IDR-00..15`) selected by `hash(wallet_id) % N` with periodic automated roll-up journals, or batch balance projection updates asynchronously for `allow_negative=true` system accounts while keeping `ledger.journal_entries` synchronous.
- **Status:** **OPEN (P1 — Required before high-volume scaling)**.

### [HIGH] PERF-02 — External Network I/O Inside PostgreSQL Transactions Risks Pool Exhaustion
- **Affected Files:** `internal/txengine/outbox.go:63`, `internal/payments/orders.go:60-67,155-162`, `internal/payments/settlement_recon.go:49-59,240`, `internal/riskcompliance/workflows.go:402`
- **Root Cause:** Holding DB transactions and row locks across external HTTP/Kafka calls couples PostgreSQL `MaxConns` directly to third-party partner latency.
- **Business Impact:** A 10-second bank/provider slowdown will saturate the DB connection pool and cascade into 503 errors across unrelated customer transfers.
- **Proposed Fix:** Move all external provider/broker/regulator calls outside PostgreSQL transactions using two-phase state transitions.
- **Status:** **OPEN (P0/P1)**.

### [MEDIUM] PERF-03 — `pg_advisory_xact_lock` Serialization & Unbounded Statement Queries
- **Affected Files:** `internal/financial/statements.go:43-77`, `internal/payments/settlement_recon.go:208-235`
- **Root Cause:** `ReconcileProvider` locks all matching orders (`FOR UPDATE OF po`) in a single unbounded query without batch pagination (`LIMIT`), and `pgxpool` has no `statement_timeout`/`lock_timeout`.
- **Proposed Fix:** Paginate reconciliation in bounded batches (e.g., 100 orders/batch) and enforce pool-level `statement_timeout` & `lock_timeout`.
- **Status:** **OPEN (P1)**.

### [LOW] PERF-04 — Short Local Soak Duration (15s) Insufficient to Detect Memory/Connection Leaks
- **Root Cause:** Local soak test ran 15.164s (1,611 transactions). Long-lived goroutine leaks, PostgreSQL table bloat, autovacuum lag, and Redis memory growth only manifest over multi-hour sustained load.
- **Proposed Fix:** Execute a 24-hour staging soak test (with k6/vegeta + Prometheus/pprof profiling) before production launch.
- **Status:** **OPEN (P1 — Staging Gate)**.
