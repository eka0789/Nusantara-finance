# Phase 4 — Financial Core Architecture

## 1. Overview

The Financial Core (`internal/money` and `internal/financial`, backed by PostgreSQL migration `000004_financial_core`) provides production-oriented **Account**, **Wallet**, **Internal Transfer**, and **Double-Entry Ledger** infrastructure.

**PostgreSQL 16 is the sole financial source of truth.** Redis is never used to store balances, locks, idempotency state, or financial transactions.

## 2. Core Financial Invariants

Every invariant is enforced in **both** the Go domain layer and PostgreSQL DDL/triggers so that even direct SQL cannot violate accounting integrity:

| # | Invariant | Application Enforcement | PostgreSQL Enforcement |
|---|---|---|---|
| 1 | Integer money representation | `int64` minor units in `internal/money` with overflow-checked `SafeAdd`/`SafeSub`; zero `float64` usage | `bigint` columns with `CHECK (amount > 0)` |
| 2 | Currency-specific precision | `money.LookupCurrency` (`IDR=0`, `JPY=0`, `USD/SGD/EUR/MYR=2`, `BHD=3`) | `ledger.currencies` catalog with `minor_unit_precision` FK |
| 3 | Double-entry accounting | `validateJournalRequest` requires `>= 2` entries and `SUM(DEBIT) == SUM(CREDIT)` | `DEFERRABLE INITIALLY DEFERRED` constraint triggers on `journal_transactions` & `journal_entries` |
| 4 | Immutable posted journals | No update/delete service methods | `BEFORE UPDATE OR DELETE` triggers on `journal_transactions`, `journal_entries`, and `journal_reversals` |
| 5 | Atomic posting | Single `pgx.Tx` wraps idempotency, locks, limits, journal, entries, projections, outbox, and audit | ACID transaction with deferred balance validation at `COMMIT` |
| 6 | Deadlock-free row locking | Strict hierarchical lock order: Advisory Idempotency Lock -> `accounts.accounts` (UUID ASC) -> `accounts.wallets` (UUID ASC) -> `ledger.balance_projections` (UUID ASC) | `FOR UPDATE` row locks |
| 7 | No overspending | Checked under lock before insert (`!allowNegative && next < 0`) | `CHECK (allow_negative OR (posted_balance >= 0 AND available_balance >= 0))` |
| 8 | No independent wallet balance edits | `accounts.wallets` has **no balance column**; balance is read from `ledger.balance_projections` | `balance_projections_require_journal` trigger rejects any balance update without a matching `ledger.journal_entries` row and monotonic `version` increment |
| 9 | Idempotency | `pg_advisory_xact_lock` + `platform.idempotency_records` with SHA-256 request payload hash | `PRIMARY KEY (scope, idempotency_key)` |
| 10 | Reversal-based correction | `ReverseJournal` creates an offsetting `REVERSAL` journal with inverted DEBIT/CREDIT legs | `ledger.journal_reversals` (`original_journal_id PRIMARY KEY` prevents double-reversal) |
| 11 | Transactional outbox | `writeOutbox` inserts into `platform.outbox_events` in the same `pgx.Tx` | Same ACID transaction commit |
| 12 | Append-only audit trail | `writeAudit` inserts into `audit.events` in the same `pgx.Tx` | `audit_events_no_update` trigger from migration 000002 |

## 3. Accounting Model & Chart of Accounts

Customer wallets are **Liability** accounts (`normal_balance = 'CREDIT'`) because customer deposits are obligations owed by the platform to the customer:

- **Funding a wallet (`FUNDING`)**: `DEBIT 1010 Platform Funding Nostro (Asset +)` / `CREDIT 2100 Customer Wallet (Liability +)`.
- **Debiting / withdrawing (`WITHDRAWAL`)**: `DEBIT 2100 Customer Wallet (Liability -)` / `CREDIT 1010 Platform Funding Nostro (Asset -)`.
- **Internal transfer (`TRANSFER`)**: `DEBIT Source Wallet (Liability -)` / `CREDIT Destination Wallet (Liability +)`.
- **Reversal (`REVERSAL`)**: Swaps every `DEBIT` to `CREDIT` and `CREDIT` to `DEBIT` from the original journal, linking them in `ledger.journal_reversals`.

## 4. Account Lifecycle & State Machine

```text
ACTIVE <---> FROZEN
  |            |
  +----+-------+
       v
CLOSURE_PENDING ---> ACTIVE (if cancelled)
       |
       | (only when ALL wallets have projected & ledger-derived balance == 0)
       v
    CLOSED (terminal — enforced by accounts_status_transition_guard trigger)
```

Freezing an account atomically cascades `FROZEN` status to all non-closed wallets and their underlying ledger accounts inside the same transaction.

## 5. Concurrency & Deadlock Prevention

To guarantee zero deadlocks under heavy bidirectional traffic (e.g., simultaneous `A -> B` and `B -> A` transfers):

1. Every mutating financial operation acquires locks in one fixed global order:
   - Tier 1: `pg_advisory_xact_lock(hash(scope), hash(idempotency_key))`
   - Tier 2: `accounts.accounts` sorted by `id ASC` (`FOR UPDATE`)
   - Tier 3: `accounts.wallets` sorted by `id ASC` (`FOR UPDATE OF w`)
   - Tier 4: `ledger.balance_projections` sorted by `ledger_account_id ASC` (`FOR UPDATE`)
2. Because all transactions acquire locks strictly in ascending order across tiers and ascending UUID within each tier, a wait-for cycle is impossible.

## 6. Verification & Concurrency Test Suite

All 6 mandatory concurrency tests live in [concurrency_test.go](file:///c:/Users/EkaDev/coding/nusantara-finance/internal/financial/concurrency_test.go) and run with `-race` against PostgreSQL 16, followed by `assertFinancialInvariants` after every test:

1. `TestConcurrency100SimultaneousDebits` — 100 simultaneous 1,000 IDR debits on a 50,000 IDR wallet -> exactly 50 succeed, 50 fail with `ErrInsufficientFunds`, final balance = 0.
2. `TestConcurrencyMultipleTransfers` — 60 simultaneous opposing & cyclic transfers across 4 wallets -> 0 deadlocks, exact money conservation.
3. `TestConcurrencyDuplicateIdempotencyKeys` — 25 simultaneous callers with identical idempotency key -> exactly 1 journal & 1 balance change; payload mismatch returns `ErrIdempotencyConflict`.
4. `TestConcurrencyBalanceUpdates` — 30 concurrent credits + 30 concurrent debits on the same wallet -> exact net balance and monotonic version increment.
5. `TestConcurrencySimultaneousJournalPosting` — 40 simultaneous multi-leg 3-entry journals -> exact balances across Asset, Liability, and Fee Revenue.
6. `TestConcurrencyFailedTransactionRollback` — application failure & deferred DB constraint violation leave zero partial rows across all tables.
