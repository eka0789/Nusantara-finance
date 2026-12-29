-- Schema `customers` already exists from migration 000001 (foundation schemas).
CREATE SCHEMA IF NOT EXISTS customers;

CREATE TABLE customers.profiles (
    user_id uuid PRIMARY KEY REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id),
    full_name_ciphertext bytea NOT NULL,
    date_of_birth_ciphertext bytea NOT NULL,
    identity_number_ciphertext bytea NOT NULL,
    identity_number_hash bytea NOT NULL,
    identity_number_last4 char(4) NOT NULL,
    risk_classification text NOT NULL DEFAULT 'unassessed' CHECK (risk_classification IN ('unassessed','low','medium','high','prohibited')),
    kyc_status text NOT NULL DEFAULT 'DRAFT' CHECK (kyc_status IN ('DRAFT','SUBMITTED','UNDER_REVIEW','NEEDS_CORRECTION','APPROVED','REJECTED','EXPIRED')),
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX profiles_identity_per_tenant ON customers.profiles(tenant_id,identity_number_hash);

CREATE TABLE customers.addresses (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES customers.profiles(user_id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id),
    label text NOT NULL CHECK(length(label) BETWEEN 1 AND 60),
    address_ciphertext bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX customer_addresses_owner ON customers.addresses(tenant_id,user_id);

CREATE TABLE customers.kyc_cases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES customers.profiles(user_id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id),
    status text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT','SUBMITTED','UNDER_REVIEW','NEEDS_CORRECTION','APPROVED','REJECTED','EXPIRED')),
    provider text NOT NULL DEFAULT 'mock',
    provider_reference text,
    submitted_at timestamptz,
    decided_at timestamptz,
    expires_at timestamptz,
    reviewer_user_id uuid REFERENCES identity.users(id),
    review_reason text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX kyc_cases_queue ON customers.kyc_cases(tenant_id,status,created_at);

CREATE TABLE customers.documents (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    case_id uuid NOT NULL REFERENCES customers.kyc_cases(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES customers.profiles(user_id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id),
    kind text NOT NULL CHECK (kind IN ('identity_front','identity_back','selfie','address_proof','other')),
    object_key text NOT NULL UNIQUE,
    content_type text NOT NULL CHECK (content_type IN ('image/jpeg','image/png','application/pdf')),
    size_bytes bigint NOT NULL CHECK(size_bytes BETWEEN 1 AND 10485760),
    sha256 bytea NOT NULL,
    scan_status text NOT NULL DEFAULT 'pending' CHECK (scan_status IN ('pending','clean','infected','failed')),
    uploaded_at timestamptz NOT NULL DEFAULT now(),
    scanned_at timestamptz,
    UNIQUE(case_id,kind,sha256)
);
CREATE INDEX customer_documents_case ON customers.documents(tenant_id,case_id);

CREATE TABLE customers.consents (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES customers.profiles(user_id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id),
    purpose text NOT NULL,
    version text NOT NULL,
    granted boolean NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT now(),
    ip_hash bytea,
    UNIQUE(user_id,purpose,version)
);

CREATE TABLE customers.kyc_history (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    case_id uuid NOT NULL REFERENCES customers.kyc_cases(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES customers.profiles(user_id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id),
    actor_user_id uuid REFERENCES identity.users(id),
    from_status text,
    to_status text NOT NULL,
    reason text,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX kyc_history_case ON customers.kyc_history(tenant_id,case_id,created_at);

CREATE OR REPLACE FUNCTION customers.prevent_kyc_history_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'customer KYC history is append-only'; END; $$;
CREATE TRIGGER kyc_history_append_only BEFORE UPDATE OR DELETE ON customers.kyc_history
FOR EACH ROW EXECUTE FUNCTION customers.prevent_kyc_history_mutation();

CREATE OR REPLACE FUNCTION customers.prevent_invalid_kyc_transition() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status = OLD.status THEN RETURN NEW; END IF;
 IF NOT ((OLD.status='DRAFT' AND NEW.status='SUBMITTED') OR
         (OLD.status='SUBMITTED' AND NEW.status IN ('UNDER_REVIEW','NEEDS_CORRECTION','REJECTED')) OR
         (OLD.status='UNDER_REVIEW' AND NEW.status IN ('NEEDS_CORRECTION','APPROVED','REJECTED')) OR
         (OLD.status='NEEDS_CORRECTION' AND NEW.status IN ('SUBMITTED','REJECTED')) OR
         (OLD.status='APPROVED' AND NEW.status='EXPIRED')) THEN
   RAISE EXCEPTION 'invalid KYC transition: % -> %', OLD.status, NEW.status;
 END IF;
 RETURN NEW;
END; $$;
CREATE TRIGGER kyc_transition_guard BEFORE UPDATE OF status ON customers.kyc_cases
FOR EACH ROW EXECUTE FUNCTION customers.prevent_invalid_kyc_transition();

INSERT INTO identity.permissions(code,description,resource_type,action) VALUES
('customer.profile.read','Read customer profile','customer','read'),
('customer.profile.update','Update customer profile','customer','update'),
('kyc.review','Review KYC cases','kyc','review'),
('kyc.document.read','Read KYC documents','kyc_document','read'),
('customer.risk.classify','Classify customer risk','customer_risk','classify')
ON CONFLICT(code) DO NOTHING;
INSERT INTO identity.role_permissions(role_id,permission_id)
SELECT r.id,p.id FROM identity.roles r CROSS JOIN identity.permissions p
WHERE (r.code='KYC_ANALYST' AND p.code IN ('customer.profile.read','kyc.review','kyc.document.read'))
   OR (r.code='COMPLIANCE_OFFICER' AND p.code IN ('customer.profile.read','kyc.review','kyc.document.read','customer.risk.classify'))
   OR (r.code='ADMIN' AND p.code IN ('customer.profile.read','customer.profile.update','kyc.review','kyc.document.read','customer.risk.classify'))
   OR (r.code='SUPER_ADMIN' AND p.code IN ('customer.profile.read','customer.profile.update','kyc.review','kyc.document.read','customer.risk.classify'))
ON CONFLICT DO NOTHING;
