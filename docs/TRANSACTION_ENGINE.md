# Phase 5 — Transaction and Transfer Engine

## 1. Overview

The Transaction and Transfer Engine (`internal/txengine`, migration `000005_transaction_engine`) builds on the Phase 4 double-entry ledger to provide:

- Explicit 9-state transaction lifecycle with database-enforced transitions and append-only state history.
- Internal transfers with configurable currency-specific fee schedules (`FIXED`, `BPS`, `HYBRID`) posted atomically as 2-leg or 3-leg balanced journals.
- Pending transaction authorization (maker-checker enforced: `authorized_by != initiated_by`), cancellation, and `UNKNOWN` reconciliation workflows.
- Reversal workflows inverting both principal and fee legs atomically via `ledger.journal_reversals`.
- Transaction status tracking, filtered history, and ledger-backed transaction statements.
- Concurrency-safe transactional outbox publishing using PostgreSQL `FOR UPDATE SKIP LOCKED` with exponential retry backoff.

**Critical Invariant:** `COMPLETED` is never returned until PostgreSQL `COMMIT` succeeds, and a database `CHECK (status <> 'COMPLETED' OR journal_id IS NOT NULL)` prevents marking any transaction `COMPLETED` without a committed double-entry journal.

## 2. Explicit Transaction State Machine

Enforced in both Go (`txengine.CanTransition`) and PostgreSQL trigger (`transactions.prevent_invalid_transaction_transition`):

| From | Allowed Next States |
|---|---|
| `CREATED` | `VALIDATING`, `CANCELLED`, `FAILED` |
| `VALIDATING` | `PENDING`, `PROCESSING`, `FAILED`, `CANCELLED` |
| `PENDING` | `PROCESSING`, `CANCELLED`, `FAILED`, `UNKNOWN` |
| `PROCESSING` | `COMPLETED`, `FAILED`, `UNKNOWN` |
| `UNKNOWN` | `COMPLETED`, `FAILED`, `REVERSED` |
| `COMPLETED` | `REVERSED` |
| `FAILED`, `CANCELLED`, `REVERSED` | *(terminal — no transitions permitted)* |

Every transition appends an immutable row to `transactions.transaction_state_history` (guarded by `transaction_state_history_immutable`).

## 3. API Endpoints (`/api/v1/transactions`)

| Method | Path | Permission | Description |
|---|---|---|---|
| `POST` | `/api/v1/transactions/transfers` | `transaction.create` | Execute immediate (`201 COMPLETED`) or pending (`202 PENDING`) internal transfer (`Idempotency-Key` required) |
| `GET` | `/api/v1/transactions` | `transaction.read` | Filtered transaction history (`status`, `type`, `walletId`, `from`, `to`, `limit`, `offset`) |
| `GET` | `/api/v1/transactions/fee-schedules` | `transaction.read` | List active currency-specific transfer fee schedules |
| `GET` | `/api/v1/transactions/statements` | `transaction.read` | Wallet transaction statement (`?walletId=UUID&from=RFC3339&to=RFC3339`) |
| `GET` | `/api/v1/transactions/:txID` | `transaction.read` | Transaction details with complete ordered `stateHistory` |
| `POST` | `/api/v1/transactions/:txID/authorize` | `transaction.authorize` | Maker-checker authorize & post a `PENDING` transaction |
| `POST` | `/api/v1/transactions/:txID/cancel` | Owner or `transaction.cancel` | Cancel a `CREATED`/`VALIDATING`/`PENDING` transaction |
| `POST` | `/api/v1/transactions/:txID/reverse` | `transaction.reverse` | Reverse a `COMPLETED` transaction (principal + fee) |
| `POST` | `/api/v1/transactions/:txID/mark-unknown` | `transaction.authorize` | Mark `PENDING`/`PROCESSING` transaction as `UNKNOWN` |
| `POST` | `/api/v1/transactions/:txID/resolve-failed` | `transaction.authorize` | Resolve `UNKNOWN` transaction to `FAILED` |
