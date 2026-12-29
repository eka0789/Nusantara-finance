# Phase 4 — Financial Core API Specification

All endpoints live under `/api/v1`, require `Authorization: Bearer <accessToken>`, and return the standard Nusantara Finance response envelope (`{ "data": ..., "meta": { "requestId", "timestamp" } }` or `{ "error": { "code", "message", "details" }, "meta": ... }`).

All monetary amounts are **integer minor units** (`int64`) matching the currency's precision (`IDR`: 0 decimals, `USD`/`SGD`/`EUR`/`MYR`: 2 decimals, `BHD`: 3 decimals).

## 1. Accounts

| Method | Path | Permission | Description |
|---|---|---|---|
| `POST` | `/api/v1/accounts` | `account.create` | Create account + primary holder + default limits + default `MAIN` wallet |
| `GET` | `/api/v1/accounts` | `account.read` | List authenticated user's accounts |
| `GET` | `/api/v1/accounts/:accountID` | `account.read` (owner or elevated) | Get account details, limits, and wallets |
| `PUT` | `/api/v1/accounts/:accountID/limits` | `account.manage` | Update single/daily/monthly debit, daily credit, and max balance limits |
| `POST` | `/api/v1/accounts/:accountID/freeze` | `account.manage` | Freeze account and cascade freeze to its wallets/ledger accounts |
| `POST` | `/api/v1/accounts/:accountID/unfreeze` | `account.manage` | Unfreeze account and its wallets/ledger accounts |
| `POST` | `/api/v1/accounts/:accountID/closure/request` | Owner or `account.manage` | Transition account to `CLOSURE_PENDING` |
| `POST` | `/api/v1/accounts/:accountID/closure/complete` | `account.manage` | Permanently close account after verifying all wallet balances are 0 |
| `GET` | `/api/v1/accounts/:accountID/statement` | `account.read` | Ledger-derived statement (`?from=RFC3339&to=RFC3339&walletId=UUID`) |
| `POST` | `/api/v1/accounts/:accountID/wallets` | `wallet.create` | Provision additional wallet (`MAIN`, `SAVINGS`, `ESCROW`, `MERCHANT_SETTLEMENT`, `FEES`) |

## 2. Wallets

| Method | Path | Permission | Description |
|---|---|---|---|
| `GET` | `/api/v1/wallets/:walletID` | `wallet.read` | Get wallet details and projected balance |
| `GET` | `/api/v1/wallets/:walletID/balance` | `wallet.read` | Get projected balance, live ledger-derived balance, and `reconciled` flag |
| `POST` | `/api/v1/wallets/:walletID/fund` | `ledger.post` | Credit wallet via balanced `FUNDING` journal (`Idempotency-Key` required) |
| `POST` | `/api/v1/wallets/:walletID/debit` | `transfer.create` | Debit wallet via balanced `WITHDRAWAL` journal (`Idempotency-Key` required) |

## 3. Transfers

| Method | Path | Permission | Description |
|---|---|---|---|
| `POST` | `/api/v1/transfers` | `transfer.create` | Atomic internal transfer between two wallets (`Idempotency-Key` required) |

Request body:
```json
{
  "sourceWalletId": "uuid",
  "destinationWalletId": "uuid",
  "amount": 75000,
  "description": "Invoice payment"
}
```

## 4. Ledger

| Method | Path | Permission | Description |
|---|---|---|---|
| `GET` | `/api/v1/ledger/chart-of-accounts` | `ledger.read` | List chart of accounts |
| `POST` | `/api/v1/ledger/accounts` | `ledger.post` | Create standalone ledger account (treasury, suspense, revenue, expense) |
| `GET` | `/api/v1/ledger/accounts/:ledgerAccountID` | `ledger.read` | Get ledger account and balance projection |
| `POST` | `/api/v1/ledger/journals` | `ledger.post` | Post an arbitrary balanced double-entry journal (`Idempotency-Key` supported) |
| `GET` | `/api/v1/ledger/journals/:journalID` | `ledger.read` | Get posted journal transaction and immutable entries |
| `POST` | `/api/v1/ledger/journals/:journalID/reverse` | `ledger.reverse` | Create an offsetting reversal journal (`Idempotency-Key` supported) |

## 5. Error Codes

| HTTP Status | Error Code | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Invalid UUID, amount, currency, or limit hierarchy |
| `400` | `CURRENCY_MISMATCH` | Mixed currencies across accounts/entries |
| `401` | `UNAUTHENTICATED` | Missing or invalid bearer token |
| `403` | `FORBIDDEN` | Missing RBAC permission or cross-owner access attempt |
| `404` | `NOT_FOUND` | Resource does not exist |
| `409` | `ACCOUNT_FROZEN` | Operation blocked because account or wallet is frozen |
| `409` | `ACCOUNT_CLOSED` | Operation blocked because account or wallet is closed |
| `409` | `NON_ZERO_BALANCE` | Account closure rejected because a wallet still holds funds |
| `409` | `ALREADY_REVERSED` | Journal has already been reversed |
| `409` | `IDEMPOTENCY_CONFLICT` | Same `Idempotency-Key` reused with a different request payload |
| `422` | `UNBALANCED_JOURNAL` | Fewer than 2 entries or `SUM(DEBIT) != SUM(CREDIT)` |
| `422` | `INSUFFICIENT_FUNDS` | Debit exceeds available balance on a non-negative account |
| `422` | `LIMIT_EXCEEDED` | Amount exceeds single, daily, monthly, or max-balance account limit |
