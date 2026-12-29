# Entity Relationship Diagrams

## Phase 1 status

There are **no domain tables and therefore no implemented entity relationships** in Phase 1. The only persisted structures are:

- The 16 empty PostgreSQL schemas created by migration `000001`.
- `public.schema_migrations` managed by `golang-migrate`.

Drawing an implemented ERD for Phase 1 would invent relationships that do not exist in code.

## Planned Phase 2 ERD: Identity, Customer, and KYC

The diagram below is a **design intent for Phase 2**, not a migrated schema. Column details, indexes, retention, encryption, and constraints will be finalized in the Phase 2 migrations and then reflected here as the implemented ERD.

```mermaid
erDiagram
    IDENTITY_USERS {
        uuid id PK
        string email UK
        string phone UK
        string status
        timestamptz created_at
    }
    IDENTITY_ROLES {
        uuid id PK
        string code UK
        string name
    }
    IDENTITY_PERMISSIONS {
        uuid id PK
        string code UK
    }
    IDENTITY_USER_ROLES {
        uuid user_id FK
        uuid role_id FK
        uuid granted_by FK
    }
    IDENTITY_ROLE_PERMISSIONS {
        uuid role_id FK
        uuid permission_id FK
    }
    IDENTITY_SESSIONS {
        uuid id PK
        uuid user_id FK
        uuid device_id FK
        timestamptz expires_at
        timestamptz revoked_at
    }
    IDENTITY_DEVICES {
        uuid id PK
        uuid user_id FK
        string fingerprint
        string risk_status
    }
    CUSTOMERS {
        uuid id PK
        uuid user_id FK,UK
        string full_name
        string status
    }
    CUSTOMER_ADDRESSES {
        uuid id PK
        uuid customer_id FK
        string address_type
    }
    KYC_VERIFICATIONS {
        uuid id PK
        uuid customer_id FK
        string status
        string provider_reference
    }
    KYC_DOCUMENTS {
        uuid id PK
        uuid verification_id FK
        string document_type
        string storage_reference
        string scan_status
    }
    CONSENTS {
        uuid id PK
        uuid customer_id FK
        string consent_type
        timestamptz granted_at
        timestamptz revoked_at
    }

    IDENTITY_USERS ||--o{ IDENTITY_USER_ROLES : has
    IDENTITY_ROLES ||--o{ IDENTITY_USER_ROLES : assigned
    IDENTITY_USERS ||--o{ IDENTITY_SESSIONS : opens
    IDENTITY_DEVICES ||--o{ IDENTITY_SESSIONS : used_by
    IDENTITY_USERS ||--o{ IDENTITY_DEVICES : registers
    IDENTITY_ROLES ||--o{ IDENTITY_ROLE_PERMISSIONS : grants
    IDENTITY_PERMISSIONS ||--o{ IDENTITY_ROLE_PERMISSIONS : included
    IDENTITY_USERS ||--o| CUSTOMERS : owns
    CUSTOMERS ||--o{ CUSTOMER_ADDRESSES : has
    CUSTOMERS ||--o{ KYC_VERIFICATIONS : submits
    KYC_VERIFICATIONS ||--o{ KYC_DOCUMENTS : contains
    CUSTOMERS ||--o{ CONSENTS : grants
```

## Implemented Phase 4 ERD: Financial Core (Accounts, Wallets, Double-Entry Ledger, Transfers, Idempotency, Outbox)

Implemented by migration `000004_financial_core.up.sql`. Note that `accounts.wallets` intentionally has **no balance column**; wallet balances live exclusively in `ledger.balance_projections` and are guarded by `balance_projections_require_journal` so balances can never change without a balanced posted journal entry.

```mermaid
erDiagram
    LEDGER_CURRENCIES {
        char3 code PK
        text name
        smallint minor_unit_precision
        boolean active
    }
    LEDGER_CHART_OF_ACCOUNTS {
        uuid id PK
        text code UK
        text name
        text category
        text normal_balance
        text parent_code FK
        boolean allow_negative
    }
    LEDGER_ACCOUNTS {
        uuid id PK
        text code UK
        text chart_account_code FK
        char3 currency FK
        text normal_balance
        uuid owner_user_id FK
        boolean allow_negative
        text status
    }
    LEDGER_BALANCE_PROJECTIONS {
        uuid ledger_account_id PK,FK
        char3 currency FK
        text normal_balance
        boolean allow_negative
        bigint posted_balance
        bigint available_balance
        bigint version
        uuid last_journal_id FK
    }
    LEDGER_JOURNAL_TRANSACTIONS {
        uuid id PK
        text reference UK
        text external_reference
        text journal_type
        char3 currency FK
        text status
        text idempotency_key UK
        uuid reversal_of_id FK
        timestamptz posted_at
    }
    LEDGER_JOURNAL_ENTRIES {
        uuid id PK
        uuid journal_id FK
        smallint entry_index
        uuid ledger_account_id FK
        text side
        bigint amount
        char3 currency FK
        bigint balance_after
        timestamptz posted_at
    }
    LEDGER_JOURNAL_REVERSALS {
        uuid original_journal_id PK,FK
        uuid reversal_journal_id UK,FK
        text reason
        uuid reversed_by FK
        timestamptz created_at
    }
    ACCOUNTS {
        uuid id PK
        text account_number UK
        uuid owner_user_id FK
        text account_type
        char3 currency FK
        text status
        bigint version
    }
    ACCOUNT_HOLDERS {
        uuid id PK
        uuid account_id FK
        uuid user_id FK
        text role
    }
    ACCOUNT_LIMITS {
        uuid account_id PK,FK
        char3 currency FK
        bigint single_debit_limit
        bigint daily_debit_limit
        bigint monthly_debit_limit
        bigint daily_credit_limit
        bigint max_balance_limit
    }
    WALLETS {
        uuid id PK
        text wallet_number UK
        uuid account_id FK
        uuid owner_user_id FK
        uuid ledger_account_id UK,FK
        text wallet_type
        char3 currency FK
        text status
    }
    TRANSFERS {
        uuid id PK
        text reference UK
        uuid source_wallet_id FK
        uuid destination_wallet_id FK
        bigint amount
        char3 currency FK
        uuid journal_id UK,FK
        text idempotency_key UK
        text status
    }
    PLATFORM_IDEMPOTENCY_RECORDS {
        text scope PK
        text idempotency_key PK
        bytea request_hash
        integer response_code
        jsonb response_body
        uuid resource_id
    }
    PLATFORM_OUTBOX_EVENTS {
        bigint id PK
        uuid event_id UK
        text aggregate_type
        text aggregate_id
        text event_type
        jsonb payload
        text status
    }

    LEDGER_CURRENCIES ||--o{ LEDGER_ACCOUNTS : denominates
    LEDGER_CHART_OF_ACCOUNTS ||--o{ LEDGER_ACCOUNTS : classifies
    LEDGER_ACCOUNTS ||--|| LEDGER_BALANCE_PROJECTIONS : projects
    LEDGER_JOURNAL_TRANSACTIONS ||--|{ LEDGER_JOURNAL_ENTRIES : contains
    LEDGER_ACCOUNTS ||--o{ LEDGER_JOURNAL_ENTRIES : records
    LEDGER_JOURNAL_TRANSACTIONS ||--o| LEDGER_JOURNAL_REVERSALS : reversed_by
    ACCOUNTS ||--o{ ACCOUNT_HOLDERS : held_by
    ACCOUNTS ||--|| ACCOUNT_LIMITS : bounded_by
    ACCOUNTS ||--o{ WALLETS : owns
    WALLETS ||--|| LEDGER_ACCOUNTS : backed_by
    WALLETS ||--o{ TRANSFERS : sends_or_receives
    LEDGER_JOURNAL_TRANSACTIONS ||--o| TRANSFERS : posts
```

## Later-phase expansion

| Phase | Planned ERD additions |
|---|---|
| Phase 3 Financial core | Accounts -> ledger accounts -> journals -> entries -> balance projections; transactions, transfers, idempotency records, outbox |
| Phase 4 Payments and merchants | Payment orders/providers/callbacks, virtual accounts, QR payments, merchants and merchant transactions |
| Phase 5 Operations | Settlement batches/items, reconciliation runs/items, risk events/cases/rules, compliance cases, audit/notification logs |
| Later | Lending applications, loans, installments, repayments; savings integrations |

Each expansion must preserve explicit foreign keys, schema boundaries, immutability of posted financial records, and database-level integrity checks.
