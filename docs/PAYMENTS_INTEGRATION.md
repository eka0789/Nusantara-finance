# Phase 6 — Payment and Partner Integration

## 1. Provider-Independent Architecture

Phase 6 (`internal/payments`, migration `000006_payments_partners`) decouples core financial logic from external payment rails through five Go interfaces:

1. `PaymentProvider` — base metadata, webhook secret, status inquiry, and refund.
2. `QRPaymentProvider` — dynamic/static QR generation and status inquiry.
3. `VirtualAccountProvider` — virtual account issuance and closure.
4. `DisbursementProvider` — outbound bank payouts.
5. `BankTransferProvider` — outbound/inbound bank transfers and bill payments.

Each capability is wrapped in a typed adapter (`QRAdapter`, `VirtualAccountAdapter`, `DisbursementAdapter`, `BankTransferAdapter`) inside `ProviderRegistry`, providing:

- **Production approval safety guard:** Non-sandbox providers with `ProductionApproved == false` are rejected at registration and execution time (`ErrProviderNotApproved`), reinforced by PostgreSQL `CHECK (environment = 'SANDBOX' OR production_approved = true)`.
- **Zero fabricated credentials:** Only `SANDBOX_MOCK` (`SandboxProvider`) is registered in non-production environments; no bank, BI-FAST, QRIS, or payment gateway credentials are included.
- **Exponential backoff retry:** `RetryWithBackoff` retries only `ErrProviderTransient` errors; ambiguous timeouts (`ErrProviderTimeout`) stop immediately and transition orders to `UNKNOWN`.

## 2. Webhook Security, Replay Protection & DLQ

- **HMAC-SHA256 signature verification:** Constant-time verification (`hmac.Equal`) over `"<X-Timestamp>.<rawBody>"`.
- **Timestamp validation:** Rejects missing, malformed, or stale timestamps outside `±5m`.
- **Replay protection:** `UNIQUE (provider_code, event_id)` on `payments.provider_callbacks` guarantees duplicate webhook deliveries never double-credit or double-debit.
- **Idempotent terminal state:** Callbacks arriving for already `COMPLETED`/`SETTLED`/`COMPENSATED`/`REFUNDED` orders return `200 OK` without re-posting.
- **Dead-letter queue:** Unmatched references, amount/currency mismatches, and exhausted outbound dispatches are persisted to `payments.dead_letter_events`.

## 3. Outbound Clearing, UNKNOWN State, Compensation & Reconciliation

1. Outbound orders (`DISBURSEMENT`, `BILL_PAYMENT`) atomically debit the customer wallet into `SYS-1900-{CCY}` (Clearing & Suspense) and commit `PROCESSING` **before** calling any external partner (never holding PostgreSQL row locks across network I/O).
2. If the partner times out, the order enters `UNKNOWN` — never blindly marked `FAILED`.
3. If the partner confirms `FAILED`, the compensation workflow atomically posts a balanced reversal journal (`DEBIT SYS-1900-{CCY}` / `CREDIT Customer Wallet`), links `ledger.journal_reversals`, and transitions the order to `COMPENSATED`.
4. `ReconcileProvider` queries partner status for all `UNKNOWN` and open orders, resolving confirmed completions to `COMPLETED` and confirmed failures to `COMPENSATED`, recording full auditability in `reconciliation.reconciliation_runs` and `reconciliation.reconciliation_items`.

## 4. API Endpoints (`/api/v1/payments`)

| Method | Path | Auth | Description |
|---|---|---|---|
| `POST` | `/api/v1/payments/webhooks/:providerCode` | HMAC-SHA256 + Timestamp | Signed partner webhook callback inbox |
| `POST` | `/api/v1/payments/qr` | `payment.create` | Create dynamic/static QR payment order |
| `POST` | `/api/v1/payments/virtual-accounts` | `payment.create` | Issue virtual account payment order |
| `POST` | `/api/v1/payments/disbursements` | `payment.create` | Execute outbound disbursement with clearing & compensation |
| `POST` | `/api/v1/payments/bills` | `payment.create` | Execute outbound bill payment |
| `GET` | `/api/v1/payments/orders/:orderID` | `payment.read` | Get payment order status and details |
| `POST` | `/api/v1/payments/orders/:orderID/refund` | `payment.refund` | Refund a `COMPLETED`/`SETTLED` inbound order |
| `POST` | `/api/v1/payments/settlements/run` | `settlement.manage` | Batch-settle `COMPLETED` orders for a provider & currency |
| `POST` | `/api/v1/payments/reconciliation/run` | `reconciliation.run` | Run provider reconciliation and resolve `UNKNOWN` orders |
