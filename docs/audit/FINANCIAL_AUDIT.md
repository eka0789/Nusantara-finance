# Nusantara Finance — Independent Financial & Ledger Audit

**Audit Date:** 2026-12-30  
**Scope:** Categories 5 (Financial Ledger Correctness), 6 (Transaction Concurrency), 7 (Idempotency), 12 (Payment Reliability), 14 (Reconciliation), and Financial Test Scenarios A–J.

> **Accounting Integrity Rule:** No financial accounting rules were silently modified during this audit. All fixes preserve integer minor-unit arithmetic, balanced double-entry journals, immutable posted journals, and reversal-only corrections.

---

## Critical & High Financial Findings

### [CRITICAL] FIN-01 — Auto-Compensation on Ambiguous Payment Provider Errors (Double-Spend Risk)
- **Category:** 12. Payment Reliability
- **Affected Files:** `internal/payments/orders.go:365-415` (`executeOutboundOrder`)
- **Root Cause:** Previously, only `ErrProviderTimeout` transitioned to `UNKNOWN`. Any other non-nil `dispatchErr` (including exhausted `ErrProviderTransient`, `context.Canceled`, or HTTP 502/connection reset) immediately executed `compensateOrderTx`, refunding the customer wallet even if the external provider accepted the disbursement.
- **Business Impact:** Direct financial loss (double-spend) when a bank/partner processes an outbound payout whose response fails with a transient network error.
- **Fix Implemented:** `executeOutboundOrder` now auto-compensates **exclusively** on confirmed provider rejection (`errors.Is(dispatchErr, ErrProviderRejected) || provStatus == "FAILED"`). All timeouts and ambiguous network/transient errors transition to `UNKNOWN` (with dead-letter audit record) awaiting provider reconciliation.

### [CRITICAL] FIN-02 — External Refund Executed Inside DB Transaction Before Local Ledger Debit
- **Category:** 12. Payment Reliability
- **Affected Files:** `internal/payments/settlement_recon.go:12-102` (`RefundPaymentOrder`)
- **Root Cause:** `RefundPaymentOrder` invokes `provider.Refund(...)` inside an open PostgreSQL transaction *before* debiting the customer wallet (`postTwoLegJournalTx`), and lacks idempotency caching.
- **Business Impact:** If the customer has already withdrawn funds, the local ledger debit fails (`ErrInsufficientFunds`) and rolls back *after* the external provider has already refunded the payer.
- **Proposed Fix:** Refactor to two-phase flow: debit/hold customer wallet and commit `REFUND_PROCESSING` + `IN_PROGRESS` idempotency record *before* calling `provider.Refund`, then finalize in Phase C with `UNKNOWN` fallback.
- **Status:** **OPEN (P0 — Remediation Roadmap)**.

### [HIGH] FIN-03 — Reconciliation Ignored `PENDING` Inbound Orders & Failed to Credit Delayed Confirmations (Scenario G)
- **Category:** 12. Payment Reliability / 14. Reconciliation
- **Affected Files:** `internal/payments/settlement_recon.go:208-290` (`ReconcileProvider`)
- **Root Cause:** `ReconcileProvider` excluded `PENDING` orders (the initial state of all QR/VA inbound orders) and did not post the `FUNDING` ledger journal or verify `provRes.Amount == o.amount` when resolving confirmed orders.
- **Fix Implemented & Verified:** `ReconcileProvider` now includes `PENDING` orders, checks `provRes.Amount != o.amount` first, and atomically posts the inbound `FUNDING` journal + marks `COMPLETED`/`PAID` when provider inquiry confirms an inbound `PENDING` order succeeded. Verified by `TestAuditScenarioG_DelayedInboundConfirmationReconciliation` (`internal/payments/audit_scenarios_test.go`).

### [HIGH] FIN-04 — Integer Overflow in BPS Fee Calculation
- **Category:** 5. Financial Ledger Correctness
- **Affected Files:** `internal/txengine/state.go:103-109`, `internal/merchant/service.go:312`, `internal/merchant/settlement.go:90`
- **Root Cause:** `uint64(amount) * uint64(bps)` could silently wrap modulo `2^64` on extreme amounts before the `raw > 1<<62` check.
- **Fix Implemented:** `txengine.CalculateFee` now uses 128-bit `math/bits.Mul64` + `bits.Add64` + `bits.Div64`, returning `money.ErrOverflow` cleanly (verified in `internal/txengine/audit_scenarios_test.go`). Apply identical helper to `internal/merchant` in P1.

### [HIGH] FIN-05 — Merchant Reconciliation Currency, Status, Cutoff & Reversal Gaps
- **Category:** 14. Reconciliation
- **Affected Files:** `internal/merchant/reconciliation.go:59-189`, `internal/merchant/settlement.go:213-227`
- **Root Cause:** Line currency is not validated against `req.Currency`; `l.ProviderStatus` (`FAILED`/`CHARGEBACK`) is ignored during matching; T+1 transactions collected before `PeriodStart` are falsely flagged `MISSING_INTERNAL`; reversed collection journals are not excluded in `ExecuteSettlementBatch`.
- **Proposed Fix:** Enforce currency match, evaluate `l.ProviderStatus`, match by `provider_reference = ANY(...)`, and exclude journals present in `ledger.journal_reversals`.
- **Status:** **OPEN (P1)**.

### [MEDIUM] FIN-06 — Non-Atomic Statement/Balance Parity Reads & Per-Wallet Max-Balance Check
- **Category:** 5. Financial Ledger Correctness
- **Affected Files:** `internal/financial/wallets.go:165-192`, `internal/financial/statements.go:43-77`, `internal/txengine/queries.go:163-224`, `internal/financial/transfers.go:167-176`
- **Root Cause:** Multi-query parity/statement reads do not use `REPEATABLE READ`; `GetAccountStatement` uses inclusive `<= $4` (boundary overlap); `checkCreditLimitsTx` inspects one wallet instead of summing all wallets under `account_id`.
- **Status:** **OPEN (P2)**.

---

## Financial Test Scenarios Matrix (A–J)

| Scenario | Description | Post-Audit Status | Verification / Regression Test |
| :--- | :--- | :--- | :--- |
| **A** | Customer transfers money twice using same key | **PASS** (cross-user IDOR fixed) | `internal/financial/concurrency_test.go` (25 concurrent goroutines + mismatch) & `internal/financial/audit_scenarios_test.go` (replay + cross-user rejection) |
| **B** | Two withdrawals happen simultaneously | **PASS** | `internal/financial/concurrency_test.go` (`TestConcurrency100SimultaneousDebits`: 100 concurrent debits, 50 ok / 50 `ErrInsufficientFunds`, balance=0) |
| **C** | PostgreSQL connection fails during posting | **PASS** | `internal/financial/audit_scenarios_test.go` (canceled ctx mid-posting -> clean rollback, 0 partial writes, idempotent retry succeeds) & `concurrency_test.go` |
| **D** | Kafka unavailable after DB commit | **PASS (Engine) / OPEN (Daemon)** | `internal/txengine/audit_scenarios_test.go` (DB commit persists, failing sink retains `PENDING` with retry backoff, recovers when broker returns). *Production daemon wiring remains P0.* |
| **E** | Payment provider times out | **PASS** (ambiguous error bug fixed) | `internal/payments/payments_test.go` (timeout -> `UNKNOWN` -> reconciliation) + fixed `orders.go` so ambiguous transient errors also route to `UNKNOWN` |
| **F** | Provider sends duplicate callback | **PASS** | `internal/payments/payments_test.go` (same `eventId` -> `DUPLICATE`; second `eventId` on `COMPLETED` order -> idempotent `PROCESSED`, 0 double credit) |
| **G** | Payment succeeds externally; local confirmation delayed | **PASS (FIXED)** | `internal/payments/audit_scenarios_test.go` (`TestAuditScenarioG_DelayedInboundConfirmationReconciliation`: `PENDING` QR confirmed by `ReconcileProvider` -> `COMPLETED` + `FUNDING` journal posted) |
| **H** | Journal reversal requested twice | **PASS** | `internal/financial/audit_scenarios_test.go` (10 concurrent goroutines -> 1 succeeds, 9 `ErrAlreadyReversed`, invariants verified) & `txengine/engine_test.go` |
| **I** | Account frozen during transfer attempt | **PASS** (merchant bypass fixed) | `internal/financial/audit_scenarios_test.go`, `internal/txengine/audit_scenarios_test.go`, and `merchant.postMultiLegJournalTx` now enforces `la.status = 'ACTIVE'` |
| **J** | User attempts to access another customer's account | **PASS (Customer) / PARTIAL (Cross-Tenant)** | `internal/financial/audit_scenarios_test.go` (cross-user account/wallet/balance/idempotency `ErrForbidden`) & `internal/app/integration_test.go`; core privileged tenant checks fixed |
