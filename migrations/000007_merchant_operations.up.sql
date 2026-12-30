-- Phase 7: Merchant Operations, Maker-Checker Settlement, and Statement Reconciliation
-- Schemas `merchants`, `settlement`, `reconciliation`, `accounts`, `ledger`, `identity`, `platform`, `audit`
-- already exist from migration 000001.

-- ============================================================================
-- 1. MERCHANTS: Profiles, Users, API Credentials, Collection Transactions
-- ============================================================================

CREATE TABLE merchants.merchants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_code text NOT NULL UNIQUE CHECK (length(btrim(merchant_code)) BETWEEN 4 AND 40),
    tenant_id uuid NOT NULL REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    owner_user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    business_name text NOT NULL CHECK (length(btrim(business_name)) BETWEEN 2 AND 160),
    business_type text NOT NULL CHECK (business_type IN ('SOLE_PROPRIETOR', 'PT', 'CV', 'COOPERATIVE', 'ENTERPRISE')),
    tax_id_masked text NOT NULL CHECK (length(btrim(tax_id_masked)) BETWEEN 4 AND 32),
    account_id uuid NOT NULL UNIQUE REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    collection_wallet_id uuid NOT NULL UNIQUE REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    settlement_wallet_id uuid NOT NULL UNIQUE REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    fee_bps integer NOT NULL DEFAULT 100 CHECK (fee_bps BETWEEN 0 AND 10000),
    verification_status text NOT NULL DEFAULT 'PENDING' CHECK (verification_status IN ('PENDING', 'UNDER_REVIEW', 'VERIFIED', 'REJECTED', 'SUSPENDED')),
    verification_reason text,
    verified_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    verified_at timestamptz,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUSPENDED', 'CLOSED')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX merchants_tenant_idx ON merchants.merchants (tenant_id);
CREATE INDEX merchants_owner_idx ON merchants.merchants (owner_user_id);

CREATE TABLE merchants.merchant_users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id uuid NOT NULL REFERENCES merchants.merchants(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    role text NOT NULL CHECK (role IN ('OWNER', 'FINANCE', 'CASHIER', 'DEVELOPER')),
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'REVOKED')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (merchant_id, user_id)
);
CREATE INDEX merchant_users_user_idx ON merchants.merchant_users (user_id);

CREATE TABLE merchants.api_credentials (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id uuid NOT NULL REFERENCES merchants.merchants(id) ON DELETE RESTRICT,
    label text NOT NULL CHECK (length(btrim(label)) BETWEEN 2 AND 100),
    key_id text NOT NULL UNIQUE CHECK (length(btrim(key_id)) BETWEEN 8 AND 80),
    secret_hash bytea NOT NULL,
    scopes text[] NOT NULL DEFAULT ARRAY['payments:collect', 'transactions:read']::text[],
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'REVOKED')),
    created_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    last_used_at timestamptz,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX merchant_api_credentials_merchant_idx ON merchants.api_credentials (merchant_id, status);

CREATE TABLE merchants.merchant_transactions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    reference text NOT NULL UNIQUE CHECK (length(btrim(reference)) BETWEEN 4 AND 80),
    idempotency_key text NOT NULL UNIQUE CHECK (length(btrim(idempotency_key)) BETWEEN 1 AND 200),
    merchant_id uuid NOT NULL REFERENCES merchants.merchants(id) ON DELETE RESTRICT,
    provider_code text NOT NULL DEFAULT 'SANDBOX_MOCK',
    provider_reference text NOT NULL UNIQUE,
    gross_amount bigint NOT NULL CHECK (gross_amount > 0),
    fee_amount bigint NOT NULL DEFAULT 0 CHECK (fee_amount >= 0),
    net_amount bigint NOT NULL CHECK (net_amount = gross_amount - fee_amount AND net_amount > 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    status text NOT NULL DEFAULT 'COLLECTED' CHECK (status IN ('COLLECTED', 'SETTLED', 'REFUNDED', 'DISPUTED')),
    journal_id uuid NOT NULL UNIQUE REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    description text NOT NULL DEFAULT '',
    collected_at timestamptz NOT NULL DEFAULT now(),
    settled_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX merchant_transactions_merchant_status_idx ON merchants.merchant_transactions (merchant_id, status, collected_at DESC);
CREATE INDEX merchant_transactions_provider_ref_idx ON merchants.merchant_transactions (provider_code, provider_reference);

-- ============================================================================
-- 2. SETTLEMENT: Schedules, Immutable Maker-Checker Batches & Items
-- ============================================================================

CREATE TABLE settlement.settlement_schedules (
    merchant_id uuid PRIMARY KEY REFERENCES merchants.merchants(id) ON DELETE RESTRICT,
    cadence text NOT NULL DEFAULT 'DAILY' CHECK (cadence IN ('DAILY', 'WEEKLY', 'T_PLUS_1', 'MANUAL')),
    settlement_fee_fixed bigint NOT NULL DEFAULT 0 CHECK (settlement_fee_fixed >= 0),
    settlement_fee_bps integer NOT NULL DEFAULT 0 CHECK (settlement_fee_bps BETWEEN 0 AND 10000),
    min_payout_amount bigint NOT NULL DEFAULT 10000 CHECK (min_payout_amount >= 0),
    active boolean NOT NULL DEFAULT true,
    next_run_at timestamptz NOT NULL DEFAULT now() + interval '1 day',
    updated_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE settlement.merchant_settlement_batches (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    reference text NOT NULL UNIQUE CHECK (length(btrim(reference)) BETWEEN 4 AND 80),
    merchant_id uuid NOT NULL REFERENCES merchants.merchants(id) ON DELETE RESTRICT,
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    item_count integer NOT NULL CHECK (item_count > 0),
    gross_amount bigint NOT NULL CHECK (gross_amount > 0),
    fee_amount bigint NOT NULL DEFAULT 0 CHECK (fee_amount >= 0),
    net_amount bigint NOT NULL CHECK (net_amount = gross_amount - fee_amount AND net_amount > 0),
    status text NOT NULL DEFAULT 'PENDING_APPROVAL' CHECK (status IN ('PENDING_APPROVAL', 'APPROVED', 'REJECTED', 'EXECUTED')),
    maker_user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    checker_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    journal_id uuid UNIQUE REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    rejection_reason text,
    approved_at timestamptz,
    executed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (checker_user_id IS NULL OR checker_user_id <> maker_user_id),
    CHECK (status <> 'EXECUTED' OR journal_id IS NOT NULL)
);
CREATE INDEX merchant_settlement_batches_merchant_idx ON settlement.merchant_settlement_batches (merchant_id, created_at DESC);

-- Enforce immutable settlement references & terminal EXECUTED batches at the DB level.
CREATE OR REPLACE FUNCTION settlement.guard_merchant_settlement_immutability() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.reference <> OLD.reference THEN
        RAISE EXCEPTION 'settlement batch reference is immutable';
    END IF;
    IF OLD.status = 'EXECUTED' THEN
        RAISE EXCEPTION 'executed settlement batch % is immutable', OLD.reference;
    END IF;
    IF OLD.status = 'REJECTED' THEN
        RAISE EXCEPTION 'rejected settlement batch % cannot be modified', OLD.reference;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER merchant_settlement_batches_immutable_ref
    BEFORE UPDATE ON settlement.merchant_settlement_batches
    FOR EACH ROW EXECUTE FUNCTION settlement.guard_merchant_settlement_immutability();

CREATE TABLE settlement.merchant_settlement_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id uuid NOT NULL REFERENCES settlement.merchant_settlement_batches(id) ON DELETE RESTRICT,
    merchant_transaction_id uuid NOT NULL UNIQUE REFERENCES merchants.merchant_transactions(id) ON DELETE RESTRICT,
    net_amount bigint NOT NULL CHECK (net_amount > 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX merchant_settlement_items_batch_idx ON settlement.merchant_settlement_items (batch_id);

-- ============================================================================
-- 3. RECONCILIATION: Provider Statements, Reports & Exception Management
-- ============================================================================

CREATE TABLE reconciliation.provider_statements (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_code text NOT NULL,
    statement_reference text NOT NULL UNIQUE CHECK (length(btrim(statement_reference)) BETWEEN 4 AND 80),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    period_start timestamptz NOT NULL,
    period_end timestamptz NOT NULL,
    record_count integer NOT NULL DEFAULT 0 CHECK (record_count >= 0),
    total_amount bigint NOT NULL DEFAULT 0 CHECK (total_amount >= 0),
    imported_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (period_end > period_start)
);

CREATE TABLE reconciliation.provider_statement_lines (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    statement_id uuid NOT NULL REFERENCES reconciliation.provider_statements(id) ON DELETE RESTRICT,
    line_number integer NOT NULL CHECK (line_number >= 1),
    provider_reference text NOT NULL,
    amount bigint NOT NULL CHECK (amount > 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    provider_status text NOT NULL,
    settled_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (statement_id, line_number)
);
CREATE INDEX provider_statement_lines_ref_idx ON reconciliation.provider_statement_lines (provider_reference);

CREATE TABLE reconciliation.statement_reports (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    statement_id uuid NOT NULL UNIQUE REFERENCES reconciliation.provider_statements(id) ON DELETE RESTRICT,
    provider_code text NOT NULL,
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    total_lines integer NOT NULL DEFAULT 0,
    matched_count integer NOT NULL DEFAULT 0,
    duplicate_count integer NOT NULL DEFAULT 0,
    missing_internal_count integer NOT NULL DEFAULT 0,
    missing_provider_count integer NOT NULL DEFAULT 0,
    delayed_count integer NOT NULL DEFAULT 0,
    amount_mismatch_count integer NOT NULL DEFAULT 0,
    settlement_mismatch_count integer NOT NULL DEFAULT 0,
    status text NOT NULL DEFAULT 'COMPLETED' CHECK (status IN ('COMPLETED', 'COMPLETED_WITH_EXCEPTIONS')),
    generated_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE reconciliation.exceptions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    report_id uuid NOT NULL REFERENCES reconciliation.statement_reports(id) ON DELETE RESTRICT,
    provider_reference text NOT NULL,
    merchant_transaction_id uuid REFERENCES merchants.merchant_transactions(id) ON DELETE RESTRICT,
    exception_type text NOT NULL CHECK (exception_type IN (
        'DUPLICATE', 'MISSING_INTERNAL', 'MISSING_PROVIDER', 'DELAYED', 'AMOUNT_MISMATCH', 'SETTLEMENT_MISMATCH'
    )),
    expected_amount bigint NOT NULL DEFAULT 0,
    actual_amount bigint NOT NULL DEFAULT 0,
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'INVESTIGATING', 'RESOLVED', 'WAIVED')),
    details text NOT NULL DEFAULT '',
    resolution_notes text,
    resolved_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz
);
CREATE INDEX reconciliation_exceptions_report_idx ON reconciliation.exceptions (report_id, status);

-- ============================================================================
-- 4. RBAC PERMISSIONS FOR PHASE 7 MERCHANT OPERATIONS
-- ============================================================================

INSERT INTO identity.permissions (code, description, resource_type, action) VALUES
    ('merchant.onboard', 'Onboard new merchants', 'merchant', 'create'),
    ('merchant.read', 'Read merchant profile, dashboard, and transactions', 'merchant', 'read'),
    ('merchant.verify', 'Verify or reject merchant business onboarding', 'merchant', 'verify'),
    ('merchant.manage', 'Manage merchant users, credentials, and schedules', 'merchant', 'manage'),
    ('merchant.collect', 'Collect merchant payments into settlement wallet', 'merchant', 'collect'),
    ('settlement.approve', 'Approve or reject merchant settlement batches (maker-checker)', 'settlement', 'approve'),
    ('reconciliation.manage', 'Import provider statements and resolve reconciliation exceptions', 'reconciliation', 'manage')
ON CONFLICT (code) DO NOTHING;

INSERT INTO identity.role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM identity.roles r
CROSS JOIN identity.permissions p
WHERE (r.code = 'CUSTOMER' AND p.code IN ('merchant.onboard'))
   OR (r.code = 'MERCHANT' AND p.code IN ('merchant.onboard', 'merchant.read', 'merchant.manage', 'merchant.collect'))
   OR (r.code = 'OPERATIONS' AND p.code IN ('merchant.read', 'merchant.verify', 'settlement.manage', 'settlement.approve', 'reconciliation.manage'))
   OR (r.code = 'FINANCE' AND p.code IN ('merchant.read', 'settlement.manage', 'settlement.approve', 'reconciliation.manage'))
   OR (r.code = 'COMPLIANCE_OFFICER' AND p.code IN ('merchant.read', 'merchant.verify'))
   OR (r.code = 'AUDITOR' AND p.code IN ('merchant.read'))
   OR (r.code = 'ADMIN' AND p.code IN ('merchant.onboard', 'merchant.read', 'merchant.verify', 'merchant.manage', 'merchant.collect', 'settlement.manage', 'settlement.approve', 'reconciliation.manage'))
   OR (r.code = 'SUPER_ADMIN' AND p.code IN ('merchant.onboard', 'merchant.read', 'merchant.verify', 'merchant.manage', 'merchant.collect', 'settlement.manage', 'settlement.approve', 'reconciliation.manage'))
ON CONFLICT DO NOTHING;
