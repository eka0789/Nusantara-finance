# Nusantara Finance — Independent Database Integrity Audit

**Audit Date:** 2026-12-30  
**Scope:** Category 4 (Database Integrity) — schema migrations (`migrations/000001..000008`), constraints, triggers, locking strategy, indexes, connection pooling, and backup-restore integrity.

---

## Executive Summary

The PostgreSQL 16 schema architecture is a strong foundation: 8 clean, reversible migrations enforce double-entry accounting at the database layer via deferred constraint triggers (`ledger.enforce_journal_balance()`), immutability triggers (`ledger.forbid_posted_mutation()`, `risk_decisions_immutable`, `case_evidence_immutable`), non-negative balance `CHECK` constraints, and deterministic UUID-ordered `FOR UPDATE` locking. The audit identified **1 HIGH**, **3 MEDIUM**, and **3 LOW** database integrity findings.

---

## Findings

### [HIGH] DB-01 — Backup Restoration Verification Script Had Silent False-Pass & Omitted 4 of 5 Financial Invariants
- **Affected Files:** `deploy/scripts/pg-backup-restore-test.sh:23-37`, `docs/DISASTER_RECOVERY.md:18-27`
- **Root Cause:** The script printed `schema_migrations` (`dirty`) and `unbalanced_currencies` without asserting their values, exiting `0` (`PASSED`) even if the ledger was unbalanced or migrations were dirty. It also omitted per-journal balance, non-negative balance, and projection parity checks, and lacked `umask 077` / `trap` cleanup.
- **Fix Implemented:** Rewrote `deploy/scripts/pg-backup-restore-test.sh` to assert all 5 invariants (`dirty = 'f'`, `unbalanced_currencies = 0`, `unbalanced_journals = 0`, `negative_non_negative_accounts = 0`, `balance_projection_drift = 0`), failing closed (`exit 1`) on any breach, with `umask 077` and `trap cleanup EXIT`.

### [MEDIUM] DB-02 — Global `UNIQUE` Constraint on `ledger.journal_transactions.idempotency_key` Collides Across Scopes
- **Affected Files:** `migrations/000004_financial_core.up.sql:87`, `internal/financial/transfers.go:244,326`, `internal/financial/ledger.go:247`, `internal/txengine/workflows.go:421`
- **Root Cause:** `platform.idempotency_records` scopes keys by `(scope, idempotency_key)`, whereas `ledger.journal_transactions.idempotency_key` is globally unique across all journal types. Endpoints that pass unprefixed keys (`FundWallet`, `DebitWallet`, `PostJournal`, `ReverseJournal`) can collide across different operations.
- **Proposed Fix:** Prefix all `journal_transactions.idempotency_key` inserts with their operation scope (`fund:`, `debit:`, `post:`, `rev:`, `txrev:`) or migrate the unique index to `(journal_type, idempotency_key)`.
- **Status:** **OPEN (P1)**.

### [MEDIUM] DB-03 — `risk.case_evidence.case_id` Lacks Referential Integrity Validation
- **Affected Files:** `migrations/000008_risk_compliance.up.sql:117-127`, `internal/riskcompliance/workflows.go` (`AttachEvidence`)
- **Root Cause:** Because `case_id` is polymorphic (`RISK_CASE` vs `SCREENING_CASE`), there is no foreign key constraint and `AttachEvidence` does not verify that `case_id` exists in the referenced table before inserting immutable evidence.
- **Proposed Fix:** Validate target case existence (and tenant ownership) inside `AttachEvidence` before inserting.
- **Status:** **OPEN (P2)**.

### [MEDIUM] DB-04 — Missing `statement_timeout` and `lock_timeout` on PostgreSQL Connection Pool
- **Affected Files:** `internal/platform/database/postgres.go:25-30`
- **Root Cause:** `pgxpool` configures `MaxConns`, `MinConns`, `MaxConnLifetime`, `MaxConnIdleTime`, and `ConnectTimeout`, but omits PostgreSQL `statement_timeout` and `lock_timeout` runtime parameters.
- **Business Impact:** Runaway queries or contended row locks can hold connections indefinitely under traffic spikes or external call stalls.
- **Proposed Fix:** Set `ConnConfig.RuntimeParams["statement_timeout"] = "15000"` and `["lock_timeout"] = "5000"` (configurable via env).
- **Status:** **OPEN (P1)**.

### [LOW] DB-05 — Missing Composite Indexes for Reconciliation & Structuring Queries
- **Affected Files:** `migrations/000007_merchant_operations.up.sql:70-87`, `migrations/000008_risk_compliance.up.sql:50-51`
- **Root Cause:**
  1. `ImportAndReconcileStatement` filters `merchants.merchant_transactions` by `(provider_code, currency, collected_at BETWEEN ...)` with no composite index on those columns.
  2. `STRUCTURING` risk rule filters `risk.risk_events` by `(user_id, currency, amount, occurred_at >= ...)` while only `(user_id, occurred_at DESC)` is indexed.
- **Proposed Fix:** Add `CREATE INDEX CONCURRENTLY` composite indexes in migration `000009`.
- **Status:** **OPEN (P2)**.

### [LOW] DB-06 — `guard_balance_projection_update()` Does Not Enforce `NEW.last_journal_id <> OLD.last_journal_id`
- **Affected Files:** `migrations/000004_financial_core.up.sql:232-246`
- **Root Cause:** Trigger verifies `last_journal_id` exists in `ledger.journal_entries` for the account, but does not prevent reusing the previous `last_journal_id` on an erroneous update.
- **Proposed Fix:** Add `IF OLD.last_journal_id IS NOT NULL AND NEW.last_journal_id = OLD.last_journal_id THEN RAISE EXCEPTION ...`.
- **Status:** **OPEN (P3)**.

### [LOW] DB-07 — External Calls Held Inside Open PostgreSQL Transactions
- **Affected Files:** `internal/payments/orders.go:60-67,155-162`, `internal/payments/settlement_recon.go:49-59,240`, `internal/txengine/outbox.go:63`, `internal/riskcompliance/workflows.go:402`
- **Root Cause:** Multiple services perform external provider/sink/regulator calls while holding open PostgreSQL transactions and `FOR UPDATE` row locks.
- **Proposed Fix:** Refactor all external I/O to execute outside database transactions using two-phase state transitions (`PROCESSING` / lease-based outbox).
- **Status:** **OPEN (P0/P1)**.

---

## Verified Strong Database Controls
- **Double-Entry Deferred Constraint Trigger:** `ledger.enforce_journal_balance()` guarantees `SUM(DEBIT) = SUM(CREDIT)` and `COUNT(*) >= 2` per posted journal atomically at `COMMIT`.
- **Immutability Triggers:** `ledger.journal_transactions`, `ledger.journal_entries`, `transactions.transaction_state_history`, `risk.risk_decisions`, and `risk.case_evidence` reject `UPDATE`/`DELETE` at the PostgreSQL trigger level.
- **No Redis Financial Source of Truth:** Verified zero monetary balances or ledger state stored in Redis; Redis is used strictly for rate limiting and cache/health probes.
- **Deadlock Prevention:** Deterministic UUID ascending sort before `SELECT ... FOR UPDATE` on `accounts.accounts`, `accounts.wallets`, and `ledger.balance_projections`.
