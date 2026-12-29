# Database Design

## 1. Phase 1 physical state

PostgreSQL 16 is the system of record. Migration `000001_foundation_schemas` creates **schemas only**; no domain tables are created in Phase 1. This is deliberate: each table arrives with the vertical slice that uses and tests it.

| Schema | Planned ownership | Phase 1 tables |
|---|---|---|
| `platform` | Cross-cutting platform records (outbox, idempotency support when needed) | None |
| `identity` | Users, roles, permissions, sessions, devices | None |
| `customers` | Customer profiles, addresses, KYC verifications/documents, consents | None |
| `accounts` | Accounts, wallets, limits, holders | None |
| `ledger` | Chart of accounts, ledger accounts, journal transactions/entries, balance projections | None |
| `transactions` | Transactions, transfers, idempotency records | None |
| `payments` | Payment orders, providers, callbacks, virtual accounts, QR payments | None |
| `merchants` | Merchant tenants, users, merchant transactions | None |
| `lending` | Loan applications, loans, installments, repayments | None |
| `settlement` | Settlement batches and items | None |
| `reconciliation` | Reconciliation runs and items | None |
| `risk` | Risk events, cases, rules | None |
| `compliance` | Screening cases, suspicious activity reports | None |
| `audit` | Append-only audit logs | None |
| `notifications` | Notification delivery logs | None |
| `administration` | Administrative configuration, maker-checker records | None |

`golang-migrate` creates its own `schema_migrations` table in `public` (default). It stores the current version and a dirty flag.

## 2. Migration workflow

Migrations live in `migrations/` as paired files:

```text
000001_foundation_schemas.up.sql
000001_foundation_schemas.down.sql
```

They are embedded into the binaries via `//go:embed *.sql`, so the API and migration job never depend on a host file bundle.

```sh
go run ./cmd/migrate up
go run ./cmd/migrate version
go run ./cmd/migrate down -steps 1
```

In Compose:

```sh
make migrate-up
make migrate-version
make migrate-down STEPS=1
```

Production rules:

- The API startup never auto-migrates in production. `APP_ENV=production` plus `DB_AUTO_MIGRATE=true` is a configuration error.
- Run the migration binary as a dedicated one-shot job before rolling API replicas.
- The migration CLI refuses `down` in production unless `-allow-production` is passed explicitly. This guard does not replace change review, backups, or approvals.
- Migrations should use an **expand/contract** sequence for zero-downtime changes: add nullable/new structures, deploy compatible application code, backfill in verified batches, switch reads/writes, then remove old structures in a later release.
- A dirty migration state must be investigated. Do not blindly force the version forward; determine whether the partial statement committed before retrying.

## 3. Rollback behavior in Phase 1

The foundation down migration drops schemas in dependency-safe order **without `CASCADE`**. If any later migration leaves a table, view, function, or other object inside a schema, the rollback fails instead of deleting it silently. This is intentional protection for financial data.

Integration tests verify `up -> up (no change) -> version 1 -> down -> zero schemas -> up`. The test database name must end in `_test`; the test refuses to run against other database names.

## 4. Target relational model

The target entities from the master architecture are listed below. They are **not migrated yet**; the phase that owns the concern will add DDL, constraints, indexes, tests, and retention rules.

| Domain | Planned entities |
|---|---|
| Identity | `users`, `roles`, `permissions`, `user_roles`, `role_permissions`, `sessions`, `devices` |
| Customers | `customers`, `customer_addresses`, `kyc_verifications`, `kyc_documents`, `consents` |
| Accounts | `accounts`, `wallets`, `account_limits`, `account_holders` |
| Ledger | `chart_of_accounts`, `ledger_accounts`, `journal_transactions`, `journal_entries`, `balance_projections` |
| Transactions | `transactions`, `transfers`, `idempotency_records` |
| Payments | `payment_orders`, `payment_providers`, `provider_callbacks`, `virtual_accounts`, `qr_payments` |
| Merchants | `merchants`, `merchant_users`, `merchant_transactions` |
| Lending | `loan_applications`, `loans`, `loan_installments`, `loan_repayments` |
| Settlement | `settlement_batches`, `settlement_items` |
| Reconciliation | `reconciliation_runs`, `reconciliation_items` |
| Risk | `risk_events`, `risk_cases`, `risk_rules` |
| Compliance | `screening_cases`, `suspicious_activity_reports` |
| Audit / Notifications | `audit_logs`, `notification_logs` |

## 5. Conventions for all future migrations

| Concern | Rule |
|---|---|
| Naming | `snake_case`; schema-qualified table names in SQL; UUID primary keys (`uuid` generated application-side or with PostgreSQL 16 `gen_random_uuid()`) |
| Time | `timestamptz`, `created_at` and `updated_at` with database defaults; business effective times stored explicitly |
| Money | Integer minor units (`bigint`) plus ISO 4217 currency code; IDR uses integer rupiah; never `float`, `real`, or `double precision`; precision defined per currency, not assumed globally |
| Foreign keys | Explicit constraints with deliberate `ON DELETE` behavior; financial records use `RESTRICT` rather than cascade |
| Immutability | Posted journals and entries have no update/delete path. Database triggers or privileges must enforce this in addition to application checks |
| Soft delete | Only for suitable non-financial records. Never delete posted entries; never soft-delete to hide financial history |
| Unique constraints | Business keys such as idempotency scope/key, provider references, and external IDs are unique at the correct tenant/scope granularity |
| Checks | Database-level checks for positive amounts, valid states, balanced entries, and supported currency where practical |
| Indexes | Add only for known access paths: tenant + created time, account + posted time, status + next action, unique lookups. Every index is justified in the owning migration/documentation |
| Partitioning | Large append-only tables such as journal entries and transaction history are partitioned by time range after access patterns are measured; plan retention and partition maintenance with the first financial migration |
| Tenant isolation | Merchant and enterprise rows carry tenant identifiers and foreign keys; PostgreSQL row-level security is evaluated for tenant-facing tables in addition to application policy |
| Sensitive fields | Identity numbers, card data, KYC document content, and secrets are minimized, encrypted at the field level with keys in KMS/Vault, and masked in logs and admin views |
| Audit | Security-relevant and financial actions append to `audit.audit_logs` with actor, action, resource, request/correlation ID, outcome, and timestamp |
| Seed data | Role/permission reference data is seeded by reviewed migrations for the phase that introduces it; no default admin password, no production demo users, no real PII |
| Test fixtures | Live only under tests; synthetic identities and sandbox accounts only |

## 6. Financial integrity requirements (Phase 3+ gate)

No table or endpoint that moves or records money is accepted until all of these are verified against actual database state:

1. Every posted journal has at least two entries and total debit equals total credit per currency.
2. Posted journals and entries are immutable; corrections are reversal journals referencing the original.
3. Money uses integer minor units and consistent currency validation.
4. Posting, idempotency record creation, balance projection update, transaction state update, and outbox insert occur in one PostgreSQL transaction.
5. Row locks or equivalent atomic conditional updates prevent concurrent overspending.
6. Duplicate idempotency keys cannot create a second journal or second balance change.
7. Transaction limits and authorization are validated inside the same transaction as posting.
8. External payment flows model `PENDING`/`UNKNOWN`, idempotent provider requests, timeouts, retries, compensating actions, and provider reconciliation. A timeout is not treated as a confirmed failure.
9. Reconciliation jobs compare provider records, internal transactions, and ledger postings and report breaks.

## 7. Backup, retention, and recovery

Backups, point-in-time recovery, retention periods, and restoration drills are operational requirements. They are not implemented by Phase 1 migrations. The deployment baseline in [DEPLOYMENT.md](DEPLOYMENT.md) requires automated backups, encrypted storage, tested restoration, and documented RPO/RTO targets before production use. Actual retention durations must be set by compliance and business owners based on applicable Indonesian regulations and partner agreements.
