# Phase 7 — Merchant Operations, Settlement, and Statement Reconciliation

## 1. Merchant Operations (`internal/merchant`, migration `000007_merchant_operations`)

- **Onboarding & Tenant Isolation:** `OnboardMerchant` creates a dedicated `identity.tenants` record, a `MERCHANT` account, a `MERCHANT_SETTLEMENT` collection wallet (CoA `2300`), a `MAIN` settlement payout wallet (CoA `2100`), an `OWNER` membership in `merchants.merchant_users`, and a default settlement schedule in one PostgreSQL transaction.
- **Business Verification Gate:** Unverified merchants cannot issue API credentials or collect payments (`ErrMerchantNotVerified`). `VerifyMerchant` records verification decisions with reviewer, reason, audit, and outbox.
- **Merchant API Credentials:** Secrets are hashed with SHA-256 (`secret_hash`) and compared in constant time (`subtle.ConstantTimeCompare`); plaintext secrets are returned once on creation and never persisted.
- **Payment Collection & Dashboard:** `CollectPayment` calculates integer MDR fees (`fee_bps`) and posts a balanced 2- or 3-leg double-entry journal (`DEBIT SYS-1010-{CCY}` / `CREDIT collection_wallet` / `CREDIT SYS-4100-{CCY}`). `GetMerchantDashboard` aggregates live `ledger.balance_projections` and transaction volumes.

## 2. Maker-Checker Settlement Reconciled Against Ledger

- **Immutable Settlement References:** Every merchant settlement batch receives a unique `MSTL-...` reference protected by PostgreSQL trigger `merchant_settlement_batches_immutable_ref` (blocks mutating `reference` and blocks any update once `EXECUTED` or `REJECTED`).
- **Maker-Checker Approval:** Enforced in both Go and PostgreSQL `CHECK (checker_user_id IS NULL OR checker_user_id <> maker_user_id)`.
- **Ledger-Reconciled Execution:** `ExecuteSettlementBatch` verifies directly against `ledger.journal_entries` that the sum of posted credits to the merchant's collection wallet for every item in the batch equals `batch.gross_amount` before posting the settlement journal (`DEBIT collection_wallet` / `CREDIT settlement_wallet` / `CREDIT SYS-4100-{CCY}`).

## 3. Statement Reconciliation & Exception Management

`ImportAndReconcileStatement` imports partner statements into `reconciliation.provider_statements` + `provider_statement_lines`, reconciles against `merchants.merchant_transactions`, posted `ledger.journal_entries`, and `settlement.merchant_settlement_items`, and detects:

- `MATCHED`
- `DUPLICATE` (repeated `provider_reference`)
- `MISSING_INTERNAL` (present in provider statement, missing internally)
- `MISSING_PROVIDER` (present internally in period, absent from provider statement)
- `DELAYED` (provider settlement timestamp exceeds delay threshold after collection)
- `AMOUNT_MISMATCH` (provider amount != internal gross or ledger debit sum)
- `SETTLEMENT_MISMATCH` (internal `SETTLED` tx missing an `EXECUTED` settlement batch)

Every anomaly creates an `OPEN` row in `reconciliation.exceptions` that can be resolved (`RESOLVED`/`WAIVED`) with operator notes and audit trail.
