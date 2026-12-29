CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE identity.tenants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
    name text NOT NULL,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended','closed')),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE identity.users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid REFERENCES identity.tenants(id),
    email text NOT NULL,
    email_normalized text GENERATED ALWAYS AS (lower(btrim(email))) STORED,
    password_hash text,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('pending','active','locked','disabled')),
    failed_login_count integer NOT NULL DEFAULT 0 CHECK (failed_login_count >= 0),
    locked_until timestamptz,
    password_changed_at timestamptz,
    mfa_enabled boolean NOT NULL DEFAULT false,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, email_normalized)
);
CREATE INDEX users_email_lookup ON identity.users (email_normalized);
CREATE UNIQUE INDEX users_email_normalized_unique ON identity.users (email_normalized);

CREATE TABLE identity.roles (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code text NOT NULL UNIQUE,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    system_role boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE identity.permissions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code text NOT NULL UNIQUE,
    description text NOT NULL DEFAULT '',
    resource_type text NOT NULL DEFAULT '*',
    action text NOT NULL DEFAULT '*',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE identity.role_permissions (
    role_id uuid NOT NULL REFERENCES identity.roles(id) ON DELETE CASCADE,
    permission_id uuid NOT NULL REFERENCES identity.permissions(id) ON DELETE CASCADE,
    PRIMARY KEY (role_id, permission_id)
);
CREATE TABLE identity.user_roles (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    role_id uuid NOT NULL REFERENCES identity.roles(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id),
    granted_by uuid REFERENCES identity.users(id),
    granted_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    UNIQUE NULLS NOT DISTINCT (user_id, role_id, tenant_id)
);
CREATE INDEX user_roles_tenant_idx ON identity.user_roles(tenant_id, user_id);

CREATE TABLE identity.sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    tenant_id uuid REFERENCES identity.tenants(id),
    device_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    revoke_reason text,
    ip_hash bytea,
    user_agent_hash bytea
);
CREATE INDEX sessions_user_active_idx ON identity.sessions(user_id, expires_at) WHERE revoked_at IS NULL;

CREATE TABLE identity.refresh_tokens (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id uuid NOT NULL REFERENCES identity.sessions(id) ON DELETE CASCADE,
    token_hash bytea NOT NULL UNIQUE,
    parent_id uuid REFERENCES identity.refresh_tokens(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    revoked_at timestamptz
);
CREATE INDEX refresh_tokens_session_idx ON identity.refresh_tokens(session_id);

CREATE TABLE identity.devices (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    tenant_id uuid REFERENCES identity.tenants(id),
    label text NOT NULL CHECK (length(label) BETWEEN 1 AND 120),
    fingerprint_hash bytea NOT NULL,
    trusted_at timestamptz,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE(user_id, fingerprint_hash)
);
ALTER TABLE identity.sessions ADD CONSTRAINT sessions_device_fk FOREIGN KEY (device_id) REFERENCES identity.devices(id) ON DELETE SET NULL;

CREATE TABLE identity.mfa_secrets (
    user_id uuid PRIMARY KEY REFERENCES identity.users(id) ON DELETE CASCADE,
    secret_ciphertext bytea NOT NULL,
    enabled_at timestamptz,
    last_used_step bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE identity.password_resets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    token_hash bytea NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX password_resets_user_idx ON identity.password_resets(user_id, expires_at);
CREATE TABLE identity.mfa_challenges (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    token_hash bytea NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE identity.oidc_identities (
    issuer text NOT NULL,
    subject text NOT NULL,
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    email_verified boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(issuer, subject),
    UNIQUE(user_id, issuer)
);
CREATE TABLE identity.oidc_challenges (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    nonce_hash bytea NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE audit.events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_user_id uuid REFERENCES identity.users(id),
    tenant_id uuid REFERENCES identity.tenants(id),
    event_type text NOT NULL,
    resource_type text NOT NULL,
    resource_id text,
    request_id text,
    ip_hash bytea,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_events_tenant_created_idx ON audit.events(tenant_id, created_at DESC);
CREATE INDEX audit_events_actor_created_idx ON audit.events(actor_user_id, created_at DESC);
CREATE FUNCTION audit.reject_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'audit events are append-only'; END;
$$;
CREATE TRIGGER audit_events_no_update BEFORE UPDATE OR DELETE ON audit.events FOR EACH ROW EXECUTE FUNCTION audit.reject_mutation();

CREATE TABLE administration.approvals (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid REFERENCES identity.tenants(id),
    operation text NOT NULL,
    payload jsonb NOT NULL,
    maker_user_id uuid NOT NULL REFERENCES identity.users(id),
    checker_user_id uuid REFERENCES identity.users(id),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','rejected','expired')),
    created_at timestamptz NOT NULL DEFAULT now(),
    decided_at timestamptz,
    CHECK (checker_user_id IS NULL OR checker_user_id <> maker_user_id)
);
CREATE INDEX approvals_pending_idx ON administration.approvals(tenant_id, created_at) WHERE status='pending';

INSERT INTO identity.roles(code,name,description) VALUES
('CUSTOMER','Customer','Own customer resources'),
('MERCHANT','Merchant','Tenant-scoped merchant resources'),
('SUPPORT_AGENT','Support agent','Customer support with limited read access'),
('KYC_ANALYST','KYC analyst','Review KYC submissions'),
('OPERATIONS','Operations','Operational workflows'),
('FINANCE','Finance','Finance reporting and controls'),
('RISK_ANALYST','Risk analyst','Risk cases and signals'),
('COMPLIANCE_OFFICER','Compliance officer','Compliance case management'),
('BRANCH_MANAGER','Branch manager','Branch-scoped operations'),
('ADMIN','Administrator','Scoped administration'),
('SUPER_ADMIN','Super administrator','Platform administration requiring maker-checker'),
('AUDITOR','Auditor','Read-only audit access');

INSERT INTO identity.permissions(code,description,resource_type,action) VALUES
('profile.read.self','Read own profile','profile','read'),
('profile.update.self','Update own profile','profile','update'),
('merchant.read.tenant','Read merchant tenant resources','merchant','read'),
('customer.read.support','Support read of customer resources','customer','read'),
('kyc.review','Review KYC cases','kyc','review'),
('operations.manage','Manage operational workflows','operations','manage'),
('finance.read','Read financial reports','finance','read'),
('risk.manage','Manage risk cases','risk','manage'),
('compliance.manage','Manage compliance cases','compliance','manage'),
('branch.manage','Manage assigned branch resources','branch','manage'),
('identity.roles.assign','Assign roles through maker-checker','identity.roles','assign'),
('identity.permissions.manage','Manage permission catalog through maker-checker','identity.permissions','manage'),
('audit.read','Read audit events','audit','read'),
('admin.manage','Manage platform settings through maker-checker','admin','manage');

INSERT INTO identity.role_permissions(role_id,permission_id)
SELECT r.id,p.id FROM identity.roles r CROSS JOIN identity.permissions p
WHERE (r.code='CUSTOMER' AND p.code IN ('profile.read.self','profile.update.self'))
   OR (r.code='MERCHANT' AND p.code IN ('profile.read.self','profile.update.self','merchant.read.tenant'))
   OR (r.code='SUPPORT_AGENT' AND p.code IN ('customer.read.support'))
   OR (r.code='KYC_ANALYST' AND p.code IN ('kyc.review'))
   OR (r.code='OPERATIONS' AND p.code IN ('operations.manage'))
   OR (r.code='FINANCE' AND p.code IN ('finance.read'))
   OR (r.code='RISK_ANALYST' AND p.code IN ('risk.manage'))
   OR (r.code='COMPLIANCE_OFFICER' AND p.code IN ('compliance.manage'))
   OR (r.code='BRANCH_MANAGER' AND p.code IN ('branch.manage'))
   OR (r.code='ADMIN' AND p.code IN ('customer.read.support','kyc.review','operations.manage','finance.read','risk.manage','compliance.manage','branch.manage'))
   OR (r.code='SUPER_ADMIN' AND p.code IN ('identity.roles.assign','identity.permissions.manage','admin.manage'))
   OR (r.code='AUDITOR' AND p.code IN ('audit.read','finance.read'));

COMMENT ON TABLE identity.refresh_tokens IS 'Opaque refresh tokens are stored only as keyed hashes; reuse revokes the full session.';
COMMENT ON TABLE administration.approvals IS 'Maker-checker records; maker and checker must be distinct principals.';
