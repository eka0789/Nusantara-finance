-- Phase 6: Payment and Partner Integration
-- Schemas `payments`, `settlement`, `reconciliation`, `ledger`, `accounts`, `platform`, `audit`, `identity`
-- already exist from migration 000001.

-- ============================================================================
-- 1. PAYMENTS: Providers, Orders, QR, Virtual Accounts, Callbacks, DLQ
-- ============================================================================

CREATE TABLE payments.payment_providers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code text NOT NULL UNIQUE CHECK (code ~ '^[A-Z0-9_]{3,40}$'),
    name text NOT NULL CHECK (length(btrim(name)) BETWEEN 2 AND 120),
    environment text NOT NULL DEFAULT 'SANDBOX' CHECK (environment IN ('SANDBOX', 'PRODUCTION')),
    production_approved boolean NOT NULL DEFAULT false,
    capabilities text[] NOT NULL DEFAULT ARRAY[]::text[],
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DISABLED')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    -- Production real-money providers cannot be activated without explicit partner approval.
    CHECK (environment = 'SANDBOX' OR production_approved = true)
);

-- Seed sandbox-only mock provider (no real bank, BI-FAST, QRIS, or gateway credentials).
INSERT INTO payments.payment_providers (code, name, environment, production_approved, capabilities, status) VALUES
    ('SANDBOX_MOCK', 'Nusantara Sandbox Payment Provider', 'SANDBOX', false,
     ARRAY['QR_PAYMENT', 'VIRTUAL_ACCOUNT', 'BILL_PAYMENT', 'DISBURSEMENT', 'BANK_TRANSFER'], 'ACTIVE')
ON CONFLICT (code) DO NOTHING;

CREATE TABLE payments.payment_orders (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    reference text NOT NULL UNIQUE CHECK (length(btrim(reference)) BETWEEN 4 AND 80),
    idempotency_key text NOT NULL UNIQUE CHECK (length(btrim(idempotency_key)) BETWEEN 1 AND 200),
    order_type text NOT NULL CHECK (order_type IN (
        'QR_PAYMENT', 'VIRTUAL_ACCOUNT', 'BILL_PAYMENT', 'DISBURSEMENT', 'BANK_TRANSFER', 'REFUND'
    )),
    direction text NOT NULL CHECK (direction IN ('INBOUND', 'OUTBOUND')),
    provider_code text NOT NULL REFERENCES payments.payment_providers(code) ON DELETE RESTRICT,
    provider_reference text UNIQUE,
    account_id uuid NOT NULL REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    wallet_id uuid NOT NULL REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    amount bigint NOT NULL CHECK (amount > 0),
    fee_amount bigint NOT NULL DEFAULT 0 CHECK (fee_amount >= 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    status text NOT NULL DEFAULT 'CREATED' CHECK (status IN (
        'CREATED', 'PENDING', 'PROCESSING', 'COMPLETED', 'SETTLED',
        'FAILED', 'EXPIRED', 'CANCELLED', 'UNKNOWN', 'COMPENSATED', 'REFUNDED'
    )),
    journal_id uuid UNIQUE REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    compensation_journal_id uuid UNIQUE REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    refund_of_order_id uuid REFERENCES payments.payment_orders(id) ON DELETE RESTRICT,
    destination_details jsonb NOT NULL DEFAULT '{}'::jsonb,
    failure_code text,
    failure_reason text,
    initiated_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    expires_at timestamptz,
    settled_at timestamptz,
    version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (status <> 'COMPLETED' OR journal_id IS NOT NULL),
    CHECK (status <> 'COMPENSATED' OR compensation_journal_id IS NOT NULL)
);
CREATE INDEX payment_orders_wallet_created_idx ON payments.payment_orders (wallet_id, created_at DESC);
CREATE INDEX payment_orders_provider_status_idx ON payments.payment_orders (provider_code, status, created_at DESC);
CREATE INDEX payment_orders_status_idx ON payments.payment_orders (status, created_at DESC);

CREATE TABLE payments.qr_payments (
    order_id uuid PRIMARY KEY REFERENCES payments.payment_orders(id) ON DELETE RESTRICT,
    qr_type text NOT NULL CHECK (qr_type IN ('DYNAMIC', 'STATIC')),
    qr_payload text NOT NULL,
    merchant_label text NOT NULL,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE payments.virtual_accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id uuid NOT NULL UNIQUE REFERENCES payments.payment_orders(id) ON DELETE RESTRICT,
    account_id uuid NOT NULL REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    wallet_id uuid NOT NULL REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    provider_code text NOT NULL REFERENCES payments.payment_providers(code) ON DELETE RESTRICT,
    va_number text NOT NULL UNIQUE,
    bank_code text NOT NULL,
    customer_name text NOT NULL,
    expected_amount bigint NOT NULL CHECK (expected_amount > 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'PAID', 'EXPIRED', 'CLOSED')),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX virtual_accounts_wallet_idx ON payments.virtual_accounts (wallet_id, status);

CREATE TABLE payments.provider_callbacks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_code text NOT NULL REFERENCES payments.payment_providers(code) ON DELETE RESTRICT,
    event_id text NOT NULL CHECK (length(btrim(event_id)) BETWEEN 1 AND 160),
    provider_reference text NOT NULL,
    event_type text NOT NULL,
    signature_verified boolean NOT NULL,
    event_timestamp timestamptz NOT NULL,
    payload_hash bytea NOT NULL,
    payload jsonb NOT NULL,
    processing_status text NOT NULL DEFAULT 'RECEIVED' CHECK (processing_status IN ('RECEIVED', 'PROCESSED', 'DUPLICATE', 'DEAD_LETTERED')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error text,
    received_at timestamptz NOT NULL DEFAULT now(),
    processed_at timestamptz,
    UNIQUE (provider_code, event_id)
);
CREATE INDEX provider_callbacks_ref_idx ON payments.provider_callbacks (provider_code, provider_reference);

CREATE TABLE payments.dead_letter_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_type text NOT NULL CHECK (source_type IN ('WEBHOOK_CALLBACK', 'OUTBOUND_DISPATCH', 'RECONCILIATION')),
    source_id text NOT NULL,
    provider_code text NOT NULL REFERENCES payments.payment_providers(code) ON DELETE RESTRICT,
    payload jsonb NOT NULL,
    error_message text NOT NULL,
    attempts integer NOT NULL CHECK (attempts >= 1),
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'RETRIED', 'RESOLVED')),
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz
);
CREATE INDEX dead_letter_events_status_idx ON payments.dead_letter_events (status, created_at DESC);

-- ============================================================================
-- 2. SETTLEMENT: Batches & Items
-- ============================================================================

CREATE TABLE settlement.settlement_batches (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    reference text NOT NULL UNIQUE CHECK (length(btrim(reference)) BETWEEN 4 AND 80),
    provider_code text NOT NULL REFERENCES payments.payment_providers(code) ON DELETE RESTRICT,
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    total_count integer NOT NULL DEFAULT 0 CHECK (total_count >= 0),
    total_amount bigint NOT NULL DEFAULT 0 CHECK (total_amount >= 0),
    status text NOT NULL DEFAULT 'COMPLETED' CHECK (status IN ('PENDING', 'COMPLETED', 'FAILED')),
    created_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    settled_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE settlement.settlement_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id uuid NOT NULL REFERENCES settlement.settlement_batches(id) ON DELETE RESTRICT,
    payment_order_id uuid NOT NULL UNIQUE REFERENCES payments.payment_orders(id) ON DELETE RESTRICT,
    amount bigint NOT NULL CHECK (amount > 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX settlement_items_batch_idx ON settlement.settlement_items (batch_id);

-- ============================================================================
-- 3. RECONCILIATION: Provider Reconciliation Runs & Items
-- ============================================================================

CREATE TABLE reconciliation.reconciliation_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_code text NOT NULL REFERENCES payments.payment_providers(code) ON DELETE RESTRICT,
    status text NOT NULL DEFAULT 'COMPLETED' CHECK (status IN ('RUNNING', 'COMPLETED', 'FAILED')),
    checked_count integer NOT NULL DEFAULT 0 CHECK (checked_count >= 0),
    matched_count integer NOT NULL DEFAULT 0 CHECK (matched_count >= 0),
    mismatch_count integer NOT NULL DEFAULT 0 CHECK (mismatch_count >= 0),
    resolved_unknown_count integer NOT NULL DEFAULT 0 CHECK (resolved_unknown_count >= 0),
    triggered_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    started_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE reconciliation.reconciliation_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id uuid NOT NULL REFERENCES reconciliation.reconciliation_runs(id) ON DELETE RESTRICT,
    payment_order_id uuid REFERENCES payments.payment_orders(id) ON DELETE RESTRICT,
    provider_reference text NOT NULL,
    internal_status text NOT NULL,
    provider_status text NOT NULL,
    internal_amount bigint NOT NULL DEFAULT 0,
    provider_amount bigint NOT NULL DEFAULT 0,
    result text NOT NULL CHECK (result IN ('MATCHED', 'RESOLVED_UNKNOWN', 'STATUS_MISMATCH', 'AMOUNT_MISMATCH', 'MISSING_INTERNAL', 'MISSING_PROVIDER')),
    notes text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX reconciliation_items_run_idx ON reconciliation.reconciliation_items (run_id);

-- ============================================================================
-- 4. RBAC PERMISSIONS FOR PHASE 6 PAYMENTS & PARTNERS
-- ============================================================================

INSERT INTO identity.permissions (code, description, resource_type, action) VALUES
    ('payment.create', 'Create payment orders, QR, virtual accounts, bill payments, and disbursements', 'payment', 'create'),
    ('payment.read', 'Read payment orders, callbacks, and dead letters', 'payment', 'read'),
    ('payment.refund', 'Initiate payment refunds and compensations', 'payment', 'refund'),
    ('settlement.manage', 'Execute provider settlement batches', 'settlement', 'manage'),
    ('reconciliation.run', 'Run provider payment reconciliation', 'reconciliation', 'run')
ON CONFLICT (code) DO NOTHING;

INSERT INTO identity.role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM identity.roles r
CROSS JOIN identity.permissions p
WHERE (r.code = 'CUSTOMER' AND p.code IN ('payment.create', 'payment.read'))
   OR (r.code = 'MERCHANT' AND p.code IN ('payment.create', 'payment.read'))
   OR (r.code = 'OPERATIONS' AND p.code IN ('payment.read', 'payment.refund', 'settlement.manage', 'reconciliation.run'))
   OR (r.code = 'FINANCE' AND p.code IN ('payment.read', 'payment.refund', 'settlement.manage', 'reconciliation.run'))
   OR (r.code = 'AUDITOR' AND p.code IN ('payment.read'))
   OR (r.code = 'ADMIN' AND p.code IN ('payment.create', 'payment.read', 'payment.refund', 'settlement.manage', 'reconciliation.run'))
   OR (r.code = 'SUPER_ADMIN' AND p.code IN ('payment.create', 'payment.read', 'payment.refund', 'settlement.manage', 'reconciliation.run'))
ON CONFLICT DO NOTHING;
