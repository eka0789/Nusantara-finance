-- Phase 5: Transaction and Transfer Engine
-- Adds full transaction lifecycle state machine, append-only state history,
-- currency-specific transfer fee schedules, and RBAC permissions.

CREATE TABLE transactions.fee_schedules (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    transaction_type text NOT NULL CHECK (transaction_type IN ('INTERNAL_TRANSFER', 'INSTANT_FEE_TRANSFER', 'MERCHANT_TRANSFER')),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    fee_mode text NOT NULL CHECK (fee_mode IN ('FIXED', 'BPS', 'HYBRID')),
    fixed_fee bigint NOT NULL DEFAULT 0 CHECK (fixed_fee >= 0),
    bps integer NOT NULL DEFAULT 0 CHECK (bps BETWEEN 0 AND 10000),
    min_fee bigint NOT NULL DEFAULT 0 CHECK (min_fee >= 0),
    max_fee bigint NOT NULL DEFAULT 0 CHECK (max_fee >= 0),
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (transaction_type, currency),
    CHECK (max_fee = 0 OR max_fee >= min_fee)
);

INSERT INTO transactions.fee_schedules (transaction_type, currency, fee_mode, fixed_fee, bps, min_fee, max_fee) VALUES
    ('INTERNAL_TRANSFER', 'IDR', 'FIXED', 0, 0, 0, 0),
    ('INSTANT_FEE_TRANSFER', 'IDR', 'FIXED', 2500, 0, 2500, 2500),
    ('MERCHANT_TRANSFER', 'IDR', 'BPS', 0, 50, 1000, 50000),
    ('INTERNAL_TRANSFER', 'USD', 'FIXED', 0, 0, 0, 0),
    ('INSTANT_FEE_TRANSFER', 'USD', 'FIXED', 100, 0, 100, 100),
    ('MERCHANT_TRANSFER', 'USD', 'BPS', 0, 50, 50, 5000)
ON CONFLICT (transaction_type, currency) DO NOTHING;

CREATE TABLE transactions.transactions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    reference text NOT NULL UNIQUE CHECK (length(btrim(reference)) BETWEEN 4 AND 80),
    idempotency_key text NOT NULL UNIQUE CHECK (length(btrim(idempotency_key)) BETWEEN 1 AND 200),
    transaction_type text NOT NULL CHECK (transaction_type IN ('INTERNAL_TRANSFER', 'INSTANT_FEE_TRANSFER', 'MERCHANT_TRANSFER')),
    status text NOT NULL DEFAULT 'CREATED' CHECK (status IN (
        'CREATED', 'VALIDATING', 'PENDING', 'PROCESSING',
        'COMPLETED', 'FAILED', 'CANCELLED', 'REVERSED', 'UNKNOWN'
    )),
    source_account_id uuid NOT NULL REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    destination_account_id uuid NOT NULL REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    source_wallet_id uuid NOT NULL REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    destination_wallet_id uuid NOT NULL REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    amount bigint NOT NULL CHECK (amount > 0),
    fee_amount bigint NOT NULL DEFAULT 0 CHECK (fee_amount >= 0),
    total_debit_amount bigint NOT NULL CHECK (total_debit_amount = amount + fee_amount),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    journal_id uuid UNIQUE REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    reversal_journal_id uuid UNIQUE REFERENCES ledger.journal_transactions(id) ON DELETE RESTRICT,
    description text NOT NULL DEFAULT '',
    failure_code text,
    failure_reason text,
    initiated_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    authorized_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    CHECK (source_wallet_id <> destination_wallet_id),
    CHECK (status <> 'COMPLETED' OR journal_id IS NOT NULL),
    CHECK (status <> 'REVERSED' OR reversal_journal_id IS NOT NULL)
);

CREATE INDEX transactions_source_wallet_created_idx ON transactions.transactions (source_wallet_id, created_at DESC);
CREATE INDEX transactions_dest_wallet_created_idx ON transactions.transactions (destination_wallet_id, created_at DESC);
CREATE INDEX transactions_source_account_created_idx ON transactions.transactions (source_account_id, created_at DESC);
CREATE INDEX transactions_dest_account_created_idx ON transactions.transactions (destination_account_id, created_at DESC);
CREATE INDEX transactions_status_created_idx ON transactions.transactions (status, created_at DESC);

CREATE OR REPLACE FUNCTION transactions.prevent_invalid_transaction_transition() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status = OLD.status THEN
        RETURN NEW;
    END IF;
    IF NOT (
        (OLD.status = 'CREATED'    AND NEW.status IN ('VALIDATING', 'CANCELLED', 'FAILED')) OR
        (OLD.status = 'VALIDATING' AND NEW.status IN ('PENDING', 'PROCESSING', 'FAILED', 'CANCELLED')) OR
        (OLD.status = 'PENDING'    AND NEW.status IN ('PROCESSING', 'CANCELLED', 'FAILED', 'UNKNOWN')) OR
        (OLD.status = 'PROCESSING' AND NEW.status IN ('COMPLETED', 'FAILED', 'UNKNOWN')) OR
        (OLD.status = 'UNKNOWN'    AND NEW.status IN ('COMPLETED', 'FAILED', 'REVERSED')) OR
        (OLD.status = 'COMPLETED'  AND NEW.status = 'REVERSED')
    ) THEN
        RAISE EXCEPTION 'invalid transaction state transition: % -> %', OLD.status, NEW.status;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER transactions_state_transition_guard
    BEFORE UPDATE OF status ON transactions.transactions
    FOR EACH ROW EXECUTE FUNCTION transactions.prevent_invalid_transaction_transition();

CREATE TABLE transactions.transaction_state_history (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    transaction_id uuid NOT NULL REFERENCES transactions.transactions(id) ON DELETE RESTRICT,
    from_status text,
    to_status text NOT NULL CHECK (to_status IN (
        'CREATED', 'VALIDATING', 'PENDING', 'PROCESSING',
        'COMPLETED', 'FAILED', 'CANCELLED', 'REVERSED', 'UNKNOWN'
    )),
    actor_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    reason text NOT NULL DEFAULT '',
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX transaction_state_history_tx_idx ON transactions.transaction_state_history (transaction_id, id ASC);

CREATE OR REPLACE FUNCTION transactions.prevent_state_history_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'transaction state history is append-only';
END;
$$;

CREATE TRIGGER transaction_state_history_immutable
    BEFORE UPDATE OR DELETE ON transactions.transaction_state_history
    FOR EACH ROW EXECUTE FUNCTION transactions.prevent_state_history_mutation();

-- RBAC permissions for Phase 5 Transaction and Transfer Engine.
INSERT INTO identity.permissions (code, description, resource_type, action) VALUES
    ('transaction.create', 'Initiate transactions and internal transfers', 'transaction', 'create'),
    ('transaction.read', 'Read transaction status, history, and statements', 'transaction', 'read'),
    ('transaction.authorize', 'Authorize pending transactions', 'transaction', 'authorize'),
    ('transaction.cancel', 'Cancel pending or created transactions', 'transaction', 'cancel'),
    ('transaction.reverse', 'Reverse completed transactions', 'transaction', 'reverse'),
    ('outbox.publish', 'Publish pending transactional outbox events', 'outbox', 'publish')
ON CONFLICT (code) DO NOTHING;

INSERT INTO identity.role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM identity.roles r
CROSS JOIN identity.permissions p
WHERE (r.code = 'CUSTOMER' AND p.code IN ('transaction.create', 'transaction.read', 'transaction.cancel'))
   OR (r.code = 'MERCHANT' AND p.code IN ('transaction.create', 'transaction.read', 'transaction.cancel'))
   OR (r.code = 'OPERATIONS' AND p.code IN ('transaction.read', 'transaction.authorize', 'transaction.cancel', 'outbox.publish'))
   OR (r.code = 'FINANCE' AND p.code IN ('transaction.read', 'transaction.authorize', 'transaction.reverse', 'outbox.publish'))
   OR (r.code = 'COMPLIANCE_OFFICER' AND p.code IN ('transaction.read', 'transaction.cancel'))
   OR (r.code = 'AUDITOR' AND p.code IN ('transaction.read'))
   OR (r.code = 'ADMIN' AND p.code IN ('transaction.create', 'transaction.read', 'transaction.authorize', 'transaction.cancel', 'transaction.reverse', 'outbox.publish'))
   OR (r.code = 'SUPER_ADMIN' AND p.code IN ('transaction.create', 'transaction.read', 'transaction.authorize', 'transaction.cancel', 'transaction.reverse', 'outbox.publish'))
ON CONFLICT DO NOTHING;
