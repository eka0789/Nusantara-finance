# ADR 0005: Phase 4 Financial Core (PostgreSQL Double-Entry Ledger, Row Locking, and Ledger-Backed Projections)

- **Status:** Accepted
- **Date:** 2026-12-30

## Context

Phase 4 introduces monetary accounts, wallets, internal transfers, and double-entry accounting. Financial systems fail catastrophically when balances are stored as mutable wallet columns, updated outside ledger postings, represented as floating-point numbers, or guarded only by application-level checks or Redis locks.

## Decisions

1. **PostgreSQL as the sole financial source of truth:** Redis is strictly excluded from balance storage, financial locking, and idempotency. All financial state changes occur inside a single PostgreSQL `pgx.Tx`.
2. **Integer minor units with currency-specific precision:** Monetary values use `int64` (`bigint`) paired with `ledger.currencies.minor_unit_precision` (`IDR=0`, `USD=2`, `BHD=3`, etc.) and overflow-checked arithmetic in `internal/money`.
3. **No balance column on `accounts.wallets`:** Every wallet maps 1:1 to a `ledger.ledger_accounts` liability account and its `ledger.balance_projections` row. A `BEFORE UPDATE` trigger (`balance_projections_require_journal`) physically blocks any balance change that does not reference a matching `ledger.journal_entries` row with a monotonic `version` increment.
4. **Deferred database-level double-entry verification:** `DEFERRABLE INITIALLY DEFERRED` constraint triggers on `ledger.journal_transactions` and `ledger.journal_entries` enforce `entry_count >= 2`, currency consistency, and `SUM(DEBIT) = SUM(CREDIT) > 0` on `COMMIT`.
5. **Immutable posted journals with separate reversal link table:** `BEFORE UPDATE OR DELETE` triggers make `journal_transactions`, `journal_entries`, and `journal_reversals` strictly append-only. Storing reversal links in `ledger.journal_reversals (original_journal_id PRIMARY KEY)` prevents double-reversals without ever issuing an `UPDATE` against `journal_transactions`.
6. **Deadlock-free deterministic locking & concurrent idempotency:** Transactions acquire `pg_advisory_xact_lock(hash(scope), hash(key))` first, then lock `accounts.accounts`, `accounts.wallets`, and `ledger.balance_projections` in ascending UUID order (`FOR UPDATE`).

## Consequences

- Concurrent opposing transfers (`A -> B` and `B -> A`) cannot deadlock.
- Concurrent duplicate idempotency keys serialize cleanly and return the exact original result without unique-constraint failures or double posting.
- Even direct SQL tampering against posted journals or balance projections is rejected by PostgreSQL triggers.
