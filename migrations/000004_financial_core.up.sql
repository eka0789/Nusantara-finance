-- Phase 4: Financial Core (Accounts, Wallets, Double-Entry Ledger, Transfers, Idempotency, Outbox)
-- Schemas `accounts`, `ledger`, `transactions`, `platform`, `audit`, `identity` exist from migration 000001.

-- ============================================================================
-- 1. LEDGER: Currencies & Chart of Accounts
-- ============================================================================

CREATE TABLE ledger.currencies (
    code char(3) PRIMARY KEY CHECK (code ~ '^[A-Z]{3}$'),
    name text NOT NULL,
    minor_unit_precision smallint NOT NULL CHECK (minor_unit_precision BETWEEN 0 AND 4),
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO ledger.currencies (code, name, minor_unit_precision) VALUES
    ('IDR', 'Indonesian Rupiah', 0),
    ('USD', 'US Dollar', 2),
    ('SGD', 'Singapore Dollar', 2),
    ('EUR', 'Euro', 2),
    ('JPY', 'Japanese Yen', 0),
    ('MYR', 'Malaysian Ringgit', 2),
    ('BHD', 'Bahraini Dinar', 3)
ON CONFLICT (code) DO NOTHING;

CREATE TABLE ledger.chart_of_accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code text NOT NULL UNIQUE CHECK (code ~ '^[0-9]{4,12}$'),
    name text NOT NULL CHECK (length(btrim(name)) BETWEEN 2 AND 160),
    category text NOT NULL CHECK (category IN ('ASSET', 'LIABILITY', 'EQUITY', 'REVENUE', 'EXPENSE')),
    normal_balance text NOT NULL CHECK (normal_balance IN ('DEBIT', 'CREDIT')),
    parent_code text REFERENCES ledger.chart_of_accounts(code) ON DELETE RESTRICT,
    is_system boolean NOT NULL DEFAULT false,
    allow_negative boolean NOT NULL DEFAULT false,
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (category IN ('ASSET', 'EXPENSE') AND normal_balance = 'DEBIT')
        OR (category IN ('LIABILITY', 'EQUITY', 'REVENUE') AND normal_balance = 'CREDIT')
    )
);

INSERT INTO ledger.chart_of_accounts (code, name, category, normal_balance, parent_code, is_system, allow_negative) VALUES
    ('1000', 'Cash and Treasury Assets', 'ASSET', 'DEBIT', NULL, true, true),
    ('1010', 'Platform Funding and Nostro', 'ASSET', 'DEBIT', '1000', true, true),
    ('1900', 'Clearing and Suspense', 'ASSET', 'DEBIT', '1000', true, true),
    ('2000', 'Customer Deposit Liabilities', 'LIABILITY', 'CREDIT', NULL, true, false),
    ('2100', 'Customer Main Wallet Liabilities', 'LIABILITY', 'CREDIT', '2000', true, false),
    ('2110', 'Customer Savings Wallet Liabilities', 'LIABILITY', 'CREDIT', '2000', true, false),
    ('2200', 'Escrow Liabilities', 'LIABILITY', 'CREDIT', '2000', true, false),
    ('2300', 'Merchant Settlement Liabilities', 'LIABILITY', 'CREDIT', '2000', true, false),
    ('3000', 'Platform Equity', 'EQUITY', 'CREDIT', NULL, true, true),
    ('4000', 'Operating Revenue', 'REVENUE', 'CREDIT', NULL, true, false),
    ('4100', 'Transaction and Service Fee Revenue', 'REVENUE', 'CREDIT', '4000', true, false),
    ('5000', 'Operating Expenses', 'EXPENSE', 'DEBIT', NULL, true, false)
ON CONFLICT (code) DO NOTHING;

-- ============================================================================
-- 2. LEDGER: Ledger Accounts, Journals, Entries, Reversals, Balance Projections
-- ============================================================================

CREATE TABLE ledger.ledger_accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code text NOT NULL UNIQUE CHECK (length(btrim(code)) BETWEEN 3 AND 80),
    chart_account_code text NOT NULL REFERENCES ledger.chart_of_accounts(code) ON DELETE RESTRICT,
    name text NOT NULL CHECK (length(btrim(name)) BETWEEN 2 AND 160),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    normal_balance text NOT NULL CHECK (normal_balance IN ('DEBIT', 'CREDIT')),
    owner_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    is_system boolean NOT NULL DEFAULT false,
    allow_negative boolean NOT NULL DEFAULT false,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'FROZEN', 'CLOSED')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ledger_accounts_owner_currency_idx ON ledger.ledger_accounts (owner_user_id, currency);
CREATE INDEX ledger_accounts_coa_currency_idx ON ledger.ledger_accounts (chart_account_code, currency);
CREATE INDEX ledger_accounts_tenant_idx ON ledger.ledger_accounts (tenant_id) WHERE tenant_id IS NOT NULL;

CREATE TABLE ledger.journal_transactions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    reference text NOT NULL UNIQUE CHECK (length(btrim(reference)) BETWEEN 4 AND 80),
    external_reference text,
    journal_type text NOT NULL CHECK (journal_type IN ('POSTING', 'TRANSFER', 'FUNDING', 'WITHDRAWAL', 'FEE', 'ADJUSTMENT', 'REVERSAL')),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    status text NOT NULL DEFAULT 'POSTED' CHECK (status = 'POSTED'),
    description text NOT NULL CHECK (length(btrim(description)) BETWEEN 1 AND 500),
    idempotency_key text UNIQUE,
    reversal_of_id uuid REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    posted_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    effective_at timestamptz NOT NULL DEFAULT now(),
    posted_at timestamptz NOT NULL DEFAULT now(),
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX journal_transactions_posted_at_idx ON ledger.journal_transactions (posted_at DESC);
CREATE INDEX journal_transactions_external_ref_idx ON ledger.journal_transactions (external_reference) WHERE external_reference IS NOT NULL;
CREATE INDEX journal_transactions_reversal_of_idx ON ledger.journal_transactions (reversal_of_id) WHERE reversal_of_id IS NOT NULL;

CREATE TABLE ledger.journal_entries (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    journal_id uuid NOT NULL REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    entry_index smallint NOT NULL CHECK (entry_index >= 0),
    ledger_account_id uuid NOT NULL REFERENCES ledger.ledger_accounts(id) ON DELETE RESTRICT,
    side text NOT NULL CHECK (side IN ('DEBIT', 'CREDIT')),
    amount bigint NOT NULL CHECK (amount > 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    balance_after bigint NOT NULL,
    description text NOT NULL DEFAULT '',
    posted_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (journal_id, entry_index)
);
CREATE INDEX journal_entries_account_posted_idx ON ledger.journal_entries (ledger_account_id, posted_at DESC, id);
CREATE INDEX journal_entries_journal_idx ON ledger.journal_entries (journal_id);

CREATE TABLE ledger.journal_reversals (
    original_journal_id uuid PRIMARY KEY REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    reversal_journal_id uuid NOT NULL UNIQUE REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    reason text NOT NULL CHECK (length(btrim(reason)) BETWEEN 1 AND 500),
    reversed_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (original_journal_id <> reversal_journal_id)
);

CREATE TABLE ledger.balance_projections (
    ledger_account_id uuid PRIMARY KEY REFERENCES ledger.ledger_accounts(id) ON DELETE RESTRICT,
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    normal_balance text NOT NULL CHECK (normal_balance IN ('DEBIT', 'CREDIT')),
    allow_negative boolean NOT NULL DEFAULT false,
    posted_balance bigint NOT NULL DEFAULT 0,
    available_balance bigint NOT NULL DEFAULT 0,
    pending_debit bigint NOT NULL DEFAULT 0 CHECK (pending_debit >= 0),
    pending_credit bigint NOT NULL DEFAULT 0 CHECK (pending_credit >= 0),
    version bigint NOT NULL DEFAULT 0 CHECK (version >= 0),
    last_journal_id uuid REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (allow_negative OR (posted_balance >= 0 AND available_balance >= 0))
);

-- Immutability triggers for posted journals, entries, and reversals.
CREATE OR REPLACE FUNCTION ledger.prevent_journal_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'posted ledger records are immutable; use reversal journals for corrections';
END;
$$;

CREATE TRIGGER journal_transactions_immutable
    BEFORE UPDATE OR DELETE ON ledger.journal_transactions
    FOR EACH ROW EXECUTE FUNCTION ledger.prevent_journal_mutation();

CREATE TRIGGER journal_entries_immutable
    BEFORE UPDATE OR DELETE ON ledger.journal_entries
    FOR EACH ROW EXECUTE FUNCTION ledger.prevent_journal_mutation();

CREATE TRIGGER journal_reversals_immutable
    BEFORE UPDATE OR DELETE ON ledger.journal_reversals
    FOR EACH ROW EXECUTE FUNCTION ledger.prevent_journal_mutation();

-- Deferred double-entry balance enforcement trigger.
CREATE OR REPLACE FUNCTION ledger.verify_journal_balanced() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    v_journal_id uuid;
    v_journal_currency char(3);
    v_entry_count integer;
    v_debit_sum bigint;
    v_credit_sum bigint;
    v_currency_mismatch integer;
BEGIN
    IF TG_TABLE_NAME = 'journal_transactions' THEN
        v_journal_id := NEW.id;
    ELSE
        v_journal_id := NEW.journal_id;
    END IF;

    SELECT currency INTO v_journal_currency
    FROM ledger.journal_transactions
    WHERE id = v_journal_id;

    SELECT
        COUNT(*),
        COALESCE(SUM(CASE WHEN je.side = 'DEBIT' THEN je.amount ELSE 0 END), 0),
        COALESCE(SUM(CASE WHEN je.side = 'CREDIT' THEN je.amount ELSE 0 END), 0),
        COALESCE(SUM(CASE WHEN je.currency <> v_journal_currency OR la.currency <> v_journal_currency THEN 1 ELSE 0 END), 0)
    INTO v_entry_count, v_debit_sum, v_credit_sum, v_currency_mismatch
    FROM ledger.journal_entries je
    JOIN ledger.ledger_accounts la ON la.id = je.ledger_account_id
    WHERE je.journal_id = v_journal_id;

    IF v_entry_count < 2 THEN
        RAISE EXCEPTION 'journal % must contain at least 2 entries (got %)', v_journal_id, v_entry_count;
    END IF;
    IF v_currency_mismatch > 0 THEN
        RAISE EXCEPTION 'journal % contains currency mismatch across entries or ledger accounts', v_journal_id;
    END IF;
    IF v_debit_sum <= 0 OR v_debit_sum <> v_credit_sum THEN
        RAISE EXCEPTION 'journal % is unbalanced: debits=% credits=%', v_journal_id, v_debit_sum, v_credit_sum;
    END IF;

    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER journal_transactions_balanced
    AFTER INSERT ON ledger.journal_transactions
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION ledger.verify_journal_balanced();

CREATE CONSTRAINT TRIGGER journal_entries_balanced
    AFTER INSERT ON ledger.journal_entries
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION ledger.verify_journal_balanced();

-- Guard balance projections so balances cannot be modified without a matching posted journal entry.
CREATE OR REPLACE FUNCTION ledger.guard_balance_projection_update() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    v_has_entry boolean;
BEGIN
    IF NEW.posted_balance <> OLD.posted_balance OR NEW.available_balance <> OLD.available_balance THEN
        IF NEW.last_journal_id IS NULL THEN
            RAISE EXCEPTION 'balance projection cannot change without a posted journal_id';
        END IF;
        IF NEW.version <> OLD.version + 1 THEN
            RAISE EXCEPTION 'balance projection version must increment monotonically on balance change';
        END IF;
        SELECT EXISTS (
            SELECT 1
            FROM ledger.journal_entries je
            WHERE je.journal_id = NEW.last_journal_id
              AND je.ledger_account_id = NEW.ledger_account_id
        ) INTO v_has_entry;
        IF NOT v_has_entry THEN
            RAISE EXCEPTION 'balance projection update for account % requires a journal entry in journal %',
                NEW.ledger_account_id, NEW.last_journal_id;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER balance_projections_require_journal
    BEFORE UPDATE ON ledger.balance_projections
    FOR EACH ROW EXECUTE FUNCTION ledger.guard_balance_projection_update();

-- Seed system funding & fee ledger accounts for IDR and USD so funding/withdrawal/fee journals have counterparties.
INSERT INTO ledger.ledger_accounts (code, chart_account_code, name, currency, normal_balance, is_system, allow_negative) VALUES
    ('SYS-1010-IDR', '1010', 'Platform Funding Nostro (IDR)', 'IDR', 'DEBIT', true, true),
    ('SYS-1900-IDR', '1900', 'Clearing and Suspense (IDR)', 'IDR', 'DEBIT', true, true),
    ('SYS-4100-IDR', '4100', 'Platform Fee Revenue (IDR)', 'IDR', 'CREDIT', true, false),
    ('SYS-1010-USD', '1010', 'Platform Funding Nostro (USD)', 'USD', 'DEBIT', true, true),
    ('SYS-1900-USD', '1900', 'Clearing and Suspense (USD)', 'USD', 'DEBIT', true, true),
    ('SYS-4100-USD', '4100', 'Platform Fee Revenue (USD)', 'USD', 'CREDIT', true, false)
ON CONFLICT (code) DO NOTHING;

INSERT INTO ledger.balance_projections (ledger_account_id, currency, normal_balance, allow_negative)
SELECT id, currency, normal_balance, allow_negative
FROM ledger.ledger_accounts
WHERE is_system = true
ON CONFLICT (ledger_account_id) DO NOTHING;

-- ============================================================================
-- 3. ACCOUNTS & WALLETS (No independently mutable wallet balance column)
-- ============================================================================

CREATE TABLE accounts.accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_number text NOT NULL UNIQUE CHECK (length(btrim(account_number)) BETWEEN 8 AND 40),
    owner_user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    account_type text NOT NULL DEFAULT 'PERSONAL' CHECK (account_type IN ('PERSONAL', 'BUSINESS', 'MERCHANT', 'TREASURY')),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'FROZEN', 'CLOSURE_PENDING', 'CLOSED')),
    freeze_reason text,
    frozen_at timestamptz,
    frozen_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    closure_reason text,
    closure_requested_at timestamptz,
    closure_requested_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    closed_at timestamptz,
    closed_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX accounts_owner_status_idx ON accounts.accounts (owner_user_id, status);
CREATE INDEX accounts_tenant_created_idx ON accounts.accounts (tenant_id, created_at DESC) WHERE tenant_id IS NOT NULL;

CREATE OR REPLACE FUNCTION accounts.prevent_invalid_account_transition() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status = OLD.status THEN
        RETURN NEW;
    END IF;
    IF NOT (
        (OLD.status = 'ACTIVE' AND NEW.status IN ('FROZEN', 'CLOSURE_PENDING')) OR
        (OLD.status = 'FROZEN' AND NEW.status IN ('ACTIVE', 'CLOSURE_PENDING')) OR
        (OLD.status = 'CLOSURE_PENDING' AND NEW.status IN ('ACTIVE', 'CLOSED'))
    ) THEN
        RAISE EXCEPTION 'invalid account status transition: % -> %', OLD.status, NEW.status;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER accounts_status_transition_guard
    BEFORE UPDATE OF status ON accounts.accounts
    FOR EACH ROW EXECUTE FUNCTION accounts.prevent_invalid_account_transition();

CREATE TABLE accounts.account_holders (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    role text NOT NULL DEFAULT 'PRIMARY' CHECK (role IN ('PRIMARY', 'JOINT', 'AUTHORIZED_SIGNER', 'VIEWER')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, user_id)
);
CREATE INDEX account_holders_user_idx ON accounts.account_holders (user_id);

CREATE TABLE accounts.account_limits (
    account_id uuid PRIMARY KEY REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    single_debit_limit bigint NOT NULL CHECK (single_debit_limit >= 0),
    daily_debit_limit bigint NOT NULL CHECK (daily_debit_limit >= 0),
    monthly_debit_limit bigint NOT NULL CHECK (monthly_debit_limit >= 0),
    daily_credit_limit bigint NOT NULL CHECK (daily_credit_limit >= 0),
    max_balance_limit bigint NOT NULL CHECK (max_balance_limit >= 0),
    updated_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (single_debit_limit <= daily_debit_limit AND daily_debit_limit <= monthly_debit_limit)
);

CREATE TABLE accounts.wallets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    wallet_number text NOT NULL UNIQUE CHECK (length(btrim(wallet_number)) BETWEEN 8 AND 40),
    account_id uuid NOT NULL REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    owner_user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    ledger_account_id uuid NOT NULL UNIQUE REFERENCES ledger.ledger_accounts(id) ON DELETE RESTRICT,
    wallet_type text NOT NULL CHECK (wallet_type IN ('MAIN', 'SAVINGS', 'ESCROW', 'MERCHANT_SETTLEMENT', 'FEES')),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'FROZEN', 'CLOSED')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, wallet_type, currency)
);
CREATE INDEX wallets_account_idx ON accounts.wallets (account_id);
CREATE INDEX wallets_owner_idx ON accounts.wallets (owner_user_id);

-- ============================================================================
-- 4. TRANSACTIONS: Internal Transfers
-- ============================================================================

CREATE TABLE transactions.transfers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    reference text NOT NULL UNIQUE CHECK (length(btrim(reference)) BETWEEN 4 AND 80),
    source_wallet_id uuid NOT NULL REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    destination_wallet_id uuid NOT NULL REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    amount bigint NOT NULL CHECK (amount > 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    journal_id uuid NOT NULL UNIQUE REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    idempotency_key text NOT NULL UNIQUE,
    status text NOT NULL DEFAULT 'POSTED' CHECK (status IN ('POSTED', 'REVERSED')),
    description text NOT NULL DEFAULT '',
    initiated_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (source_wallet_id <> destination_wallet_id)
);
CREATE INDEX transfers_source_created_idx ON transactions.transfers (source_wallet_id, created_at DESC);
CREATE INDEX transfers_dest_created_idx ON transactions.transfers (destination_wallet_id, created_at DESC);

-- ============================================================================
-- 5. PLATFORM: Idempotency Records & Transactional Outbox
-- ============================================================================

CREATE TABLE platform.idempotency_records (
    scope text NOT NULL CHECK (length(btrim(scope)) BETWEEN 1 AND 120),
    idempotency_key text NOT NULL CHECK (length(btrim(idempotency_key)) BETWEEN 1 AND 200),
    request_hash bytea NOT NULL,
    status text NOT NULL DEFAULT 'COMPLETED' CHECK (status = 'COMPLETED'),
    response_code integer NOT NULL CHECK (response_code BETWEEN 100 AND 599),
    response_body jsonb NOT NULL,
    resource_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, idempotency_key)
);
CREATE INDEX idempotency_records_created_idx ON platform.idempotency_records (created_at DESC);

CREATE TABLE platform.outbox_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    aggregate_type text NOT NULL CHECK (length(btrim(aggregate_type)) BETWEEN 1 AND 80),
    aggregate_id text NOT NULL CHECK (length(btrim(aggregate_id)) BETWEEN 1 AND 120),
    event_type text NOT NULL CHECK (length(btrim(event_type)) BETWEEN 1 AND 120),
    payload jsonb NOT NULL,
    headers jsonb NOT NULL DEFAULT '{}'::jsonb,
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'PUBLISHED', 'FAILED')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    available_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX outbox_events_pending_idx ON platform.outbox_events (available_at, id) WHERE status = 'PENDING';
CREATE INDEX outbox_events_aggregate_idx ON platform.outbox_events (aggregate_type, aggregate_id, created_at DESC);

-- ============================================================================
-- 6. IDENTITY PERMISSIONS FOR FINANCIAL CORE
-- ============================================================================

INSERT INTO identity.permissions (code, description, resource_type, action) VALUES
    ('account.create', 'Create financial accounts', 'account', 'create'),
    ('account.read', 'Read financial accounts and statements', 'account', 'read'),
    ('account.manage', 'Manage account status, limits, freeze, and closure', 'account', 'manage'),
    ('wallet.create', 'Create wallets linked to accounts', 'wallet', 'create'),
    ('wallet.read', 'Read wallet details and balances', 'wallet', 'read'),
    ('transfer.create', 'Initiate internal transfers between wallets', 'transfer', 'create'),
    ('ledger.read', 'Read chart of accounts, ledger accounts, and journals', 'ledger', 'read'),
    ('ledger.post', 'Post double-entry journals directly', 'ledger', 'post'),
    ('ledger.reverse', 'Reverse posted journals', 'ledger', 'reverse')
ON CONFLICT (code) DO NOTHING;

INSERT INTO identity.role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM identity.roles r
CROSS JOIN identity.permissions p
WHERE (r.code = 'CUSTOMER' AND p.code IN ('account.create', 'account.read', 'wallet.create', 'wallet.read', 'transfer.create'))
   OR (r.code = 'MERCHANT' AND p.code IN ('account.create', 'account.read', 'wallet.create', 'wallet.read', 'transfer.create'))
   OR (r.code = 'OPERATIONS' AND p.code IN ('account.read', 'account.manage', 'wallet.read', 'ledger.read'))
   OR (r.code = 'FINANCE' AND p.code IN ('account.read', 'wallet.read', 'ledger.read', 'ledger.post', 'ledger.reverse'))
   OR (r.code = 'COMPLIANCE_OFFICER' AND p.code IN ('account.read', 'account.manage', 'wallet.read', 'ledger.read'))
   OR (r.code = 'AUDITOR' AND p.code IN ('account.read', 'wallet.read', 'ledger.read'))
   OR (r.code = 'ADMIN' AND p.code IN ('account.create', 'account.read', 'account.manage', 'wallet.create', 'wallet.read', 'transfer.create', 'ledger.read', 'ledger.post', 'ledger.reverse'))
   OR (r.code = 'SUPER_ADMIN' AND p.code IN ('account.create', 'account.read', 'account.manage', 'wallet.create', 'wallet.read', 'transfer.create', 'ledger.read', 'ledger.post', 'ledger.reverse'))
ON CONFLICT DO NOTHING;
