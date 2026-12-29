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

## Later-phase expansion

| Phase | Planned ERD additions |
|---|---|
| Phase 3 Financial core | Accounts -> ledger accounts -> journals -> entries -> balance projections; transactions, transfers, idempotency records, outbox |
| Phase 4 Payments and merchants | Payment orders/providers/callbacks, virtual accounts, QR payments, merchants and merchant transactions |
| Phase 5 Operations | Settlement batches/items, reconciliation runs/items, risk events/cases/rules, compliance cases, audit/notification logs |
| Later | Lending applications, loans, installments, repayments; savings integrations |

Each expansion must preserve explicit foreign keys, schema boundaries, immutability of posted financial records, and database-level integrity checks.
