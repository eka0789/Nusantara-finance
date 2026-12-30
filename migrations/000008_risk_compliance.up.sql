-- Phase 8: Risk and Compliance
-- Schemas `risk`, `compliance`, `identity`, `accounts`, `transactions`, `platform`, `audit`
-- already exist from migration 000001.

-- ============================================================================
-- 1. RISK: Rules Engine, Events, Immutable Decisions, Alerts, Cases, Evidence
-- ============================================================================

CREATE TABLE risk.risk_rules (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    code text NOT NULL UNIQUE CHECK (code ~ '^[A-Z0-9_]{3,60}$'),
    name text NOT NULL CHECK (length(btrim(name)) BETWEEN 2 AND 160),
    rule_type text NOT NULL CHECK (rule_type IN ('AMOUNT_THRESHOLD', 'VELOCITY_1H', 'VELOCITY_24H_VOLUME', 'DEVICE_UNTRUSTED', 'STRUCTURING', 'WATCHLIST_MATCH')),
    condition_config jsonb NOT NULL DEFAULT '{}'::jsonb,
    score_weight integer NOT NULL CHECK (score_weight BETWEEN 1 AND 1000),
    action text NOT NULL CHECK (action IN ('ALLOW', 'FLAG', 'HOLD_FOR_REVIEW', 'BLOCK')),
    priority integer NOT NULL DEFAULT 100,
    version integer NOT NULL DEFAULT 1 CHECK (version >= 1),
    active boolean NOT NULL DEFAULT true,
    updated_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO risk.risk_rules (code, name, rule_type, condition_config, score_weight, action, priority) VALUES
    ('HIGH_VALUE_TX_IDR', 'High Value Single Transaction (IDR)', 'AMOUNT_THRESHOLD', '{"currency":"IDR","minAmount":50000000}'::jsonb, 40, 'FLAG', 10),
    ('CRITICAL_VALUE_TX_IDR', 'Critical Value Transaction Requiring Review (IDR)', 'AMOUNT_THRESHOLD', '{"currency":"IDR","minAmount":250000000}'::jsonb, 80, 'HOLD_FOR_REVIEW', 5),
    ('VELOCITY_1H_BURST', 'High 1-Hour Transaction Count Velocity', 'VELOCITY_1H', '{"maxCount":5}'::jsonb, 55, 'HOLD_FOR_REVIEW', 20),
    ('VELOCITY_24H_VOLUME_IDR', 'High 24-Hour Cumulative Volume (IDR)', 'VELOCITY_24H_VOLUME', '{"currency":"IDR","maxAmount":500000000}'::jsonb, 60, 'HOLD_FOR_REVIEW', 25),
    ('UNTRUSTED_DEVICE', 'Untrusted or Unregistered Device', 'DEVICE_UNTRUSTED', '{}'::jsonb, 35, 'FLAG', 30),
    ('STRUCTURING_PATTERN', 'Potential Structuring Just Below Reporting Threshold', 'STRUCTURING', '{"currency":"IDR","minAmount":40000000,"maxAmount":49999999,"minCount24h":3}'::jsonb, 85, 'HOLD_FOR_REVIEW', 15),
    ('WATCHLIST_ENTITY_HIT', 'Watchlist or Sanctions Indicator Hit', 'WATCHLIST_MATCH', '{}'::jsonb, 100, 'BLOCK', 1)
ON CONFLICT (code) DO NOTHING;

CREATE TABLE risk.risk_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    event_type text NOT NULL CHECK (length(btrim(event_type)) BETWEEN 2 AND 80),
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    account_id uuid REFERENCES accounts.accounts(id) ON DELETE RESTRICT,
    wallet_id uuid REFERENCES accounts.wallets(id) ON DELETE RESTRICT,
    transaction_reference text NOT NULL,
    amount bigint NOT NULL CHECK (amount >= 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    device_id uuid REFERENCES identity.devices(id) ON DELETE SET NULL,
    device_trusted boolean NOT NULL DEFAULT false,
    watchlist_hit boolean NOT NULL DEFAULT false,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    occurred_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX risk_events_user_occurred_idx ON risk.risk_events (user_id, occurred_at DESC);
CREATE INDEX risk_events_tx_ref_idx ON risk.risk_events (transaction_reference);

-- Immutable risk decision ledger preserving all 7 required audit fields.
CREATE TABLE risk.risk_decisions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    risk_event_id uuid NOT NULL REFERENCES risk.risk_events(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    risk_score integer NOT NULL CHECK (risk_score BETWEEN 0 AND 1000),
    applied_rules jsonb NOT NULL,
    evidence_references jsonb NOT NULL,
    ai_advisory jsonb NOT NULL DEFAULT '{}'::jsonb,
    ai_bypass_blocked boolean NOT NULL DEFAULT true CHECK (ai_bypass_blocked = true),
    reviewer_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    final_decision text NOT NULL CHECK (final_decision IN ('ALLOW', 'FLAG', 'HOLD_FOR_REVIEW', 'BLOCK', 'ESCALATED_AML')),
    decision_notes text NOT NULL DEFAULT '',
    decided_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX risk_decisions_event_idx ON risk.risk_decisions (risk_event_id, decided_at DESC);
CREATE INDEX risk_decisions_user_idx ON risk.risk_decisions (user_id, decided_at DESC);

CREATE OR REPLACE FUNCTION risk.prevent_decision_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'risk decisions are immutable; record a new review decision instead';
END;
$$;

CREATE TRIGGER risk_decisions_immutable
    BEFORE UPDATE OR DELETE ON risk.risk_decisions
    FOR EACH ROW EXECUTE FUNCTION risk.prevent_decision_mutation();

CREATE TABLE risk.alerts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    risk_event_id uuid NOT NULL REFERENCES risk.risk_events(id) ON DELETE RESTRICT,
    decision_id uuid NOT NULL REFERENCES risk.risk_decisions(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    severity text NOT NULL CHECK (severity IN ('LOW', 'MEDIUM', 'HIGH', 'CRITICAL')),
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'ACKNOWLEDGED', 'ESCALATED', 'DISMISSED', 'RESOLVED')),
    summary text NOT NULL,
    assigned_to uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    resolved_by uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    resolution_notes text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz
);
CREATE INDEX risk_alerts_status_severity_idx ON risk.alerts (status, severity, created_at DESC);

CREATE TABLE risk.risk_cases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    case_number text NOT NULL UNIQUE CHECK (length(btrim(case_number)) BETWEEN 4 AND 40),
    alert_id uuid REFERENCES risk.alerts(id) ON DELETE RESTRICT,
    decision_id uuid NOT NULL REFERENCES risk.risk_decisions(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    case_type text NOT NULL CHECK (case_type IN ('FRAUD_INVESTIGATION', 'SUSPICIOUS_ACTIVITY', 'VELOCITY_BREACH', 'DEVICE_COMPROMISE')),
    risk_score integer NOT NULL CHECK (risk_score BETWEEN 0 AND 1000),
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN (
        'OPEN', 'INVESTIGATING', 'PENDING_CHECKER', 'APPROVED_RELEASE', 'CONFIRMED_FRAUD', 'ESCALATED_AML', 'CLOSED'
    )),
    proposed_decision text CHECK (proposed_decision IS NULL OR proposed_decision IN ('APPROVED_RELEASE', 'CONFIRMED_FRAUD', 'ESCALATED_AML')),
    maker_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    checker_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    investigation_notes text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz,
    CHECK (checker_user_id IS NULL OR maker_user_id IS NULL OR checker_user_id <> maker_user_id)
);
CREATE INDEX risk_cases_status_idx ON risk.risk_cases (status, created_at DESC);

CREATE TABLE risk.case_evidence (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    case_scope text NOT NULL CHECK (case_scope IN ('RISK_CASE', 'AML_CASE', 'SAR')),
    case_id uuid NOT NULL,
    evidence_type text NOT NULL CHECK (evidence_type IN ('TRANSACTION_LOG', 'DEVICE_TELEMETRY', 'KYC_DOCUMENT', 'SCREENING_HIT', 'STATEMENT_EXPORT', 'ANALYST_NOTE')),
    reference_id text NOT NULL CHECK (length(btrim(reference_id)) BETWEEN 1 AND 160),
    summary text NOT NULL CHECK (length(btrim(summary)) BETWEEN 2 AND 500),
    sha256_hex text NOT NULL CHECK (length(sha256_hex) = 64),
    added_by uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX case_evidence_lookup_idx ON risk.case_evidence (case_scope, case_id, created_at ASC);

CREATE OR REPLACE FUNCTION risk.prevent_evidence_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'case evidence records are immutable';
END;
$$;

CREATE TRIGGER case_evidence_immutable
    BEFORE UPDATE OR DELETE ON risk.case_evidence
    FOR EACH ROW EXECUTE FUNCTION risk.prevent_evidence_mutation();

-- ============================================================================
-- 2. COMPLIANCE: AML Screening Cases, SARs, and Versioned Regulatory Reporting
-- ============================================================================

CREATE TABLE compliance.screening_cases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    case_number text NOT NULL UNIQUE CHECK (length(btrim(case_number)) BETWEEN 4 AND 40),
    risk_case_id uuid REFERENCES risk.risk_cases(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    trigger_reason text NOT NULL,
    risk_score integer NOT NULL CHECK (risk_score BETWEEN 0 AND 1000),
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'UNDER_REVIEW', 'PENDING_APPROVAL', 'CLEARED', 'SAR_FILED', 'BLOCKED')),
    proposed_outcome text CHECK (proposed_outcome IS NULL OR proposed_outcome IN ('CLEARED', 'SAR_FILED', 'BLOCKED')),
    maker_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    checker_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    review_notes text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    decided_at timestamptz,
    CHECK (checker_user_id IS NULL OR maker_user_id IS NULL OR checker_user_id <> maker_user_id)
);
CREATE INDEX screening_cases_status_idx ON compliance.screening_cases (status, created_at DESC);

CREATE TABLE compliance.suspicious_activity_reports (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    report_number text NOT NULL UNIQUE CHECK (length(btrim(report_number)) BETWEEN 4 AND 40),
    screening_case_id uuid NOT NULL REFERENCES compliance.screening_cases(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    tenant_id uuid REFERENCES identity.tenants(id) ON DELETE RESTRICT,
    suspicious_amount bigint NOT NULL CHECK (suspicious_amount >= 0),
    currency char(3) NOT NULL REFERENCES ledger.currencies(code) ON DELETE RESTRICT,
    narrative text NOT NULL CHECK (length(btrim(narrative)) BETWEEN 10 AND 4000),
    evidence_references jsonb NOT NULL DEFAULT '[]'::jsonb,
    adapter_code text NOT NULL,
    adapter_version text NOT NULL,
    schema_version text NOT NULL,
    status text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT', 'PENDING_APPROVAL', 'APPROVED', 'SUBMITTED', 'REJECTED')),
    maker_user_id uuid NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    checker_user_id uuid REFERENCES identity.users(id) ON DELETE RESTRICT,
    submission_reference text,
    payload_sha256 text,
    submitted_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (checker_user_id IS NULL OR checker_user_id <> maker_user_id)
);
CREATE INDEX sar_status_idx ON compliance.suspicious_activity_reports (status, created_at DESC);

-- ============================================================================
-- 3. RBAC PERMISSIONS FOR PHASE 8 RISK AND COMPLIANCE
-- ============================================================================

INSERT INTO identity.permissions (code, description, resource_type, action) VALUES
    ('risk.evaluate', 'Evaluate transaction risk and query risk decisions', 'risk', 'evaluate'),
    ('risk.rules.manage', 'Create and update risk engine rules', 'risk_rule', 'manage'),
    ('risk.cases.investigate', 'Investigate risk alerts, cases, and attach evidence', 'risk_case', 'investigate'),
    ('risk.cases.approve', 'Maker-checker approval of risk case outcomes', 'risk_case', 'approve'),
    ('compliance.aml.review', 'Review AML screening cases and draft SARs', 'aml_case', 'review'),
    ('compliance.aml.approve', 'Maker-checker approval of AML decisions and regulatory SAR submissions', 'aml_case', 'approve')
ON CONFLICT (code) DO NOTHING;

INSERT INTO identity.role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM identity.roles r
CROSS JOIN identity.permissions p
WHERE (r.code = 'RISK_ANALYST' AND p.code IN ('risk.evaluate', 'risk.rules.manage', 'risk.cases.investigate', 'risk.cases.approve'))
   OR (r.code = 'COMPLIANCE_OFFICER' AND p.code IN ('risk.evaluate', 'risk.cases.investigate', 'risk.cases.approve', 'compliance.aml.review', 'compliance.aml.approve'))
   OR (r.code = 'OPERATIONS' AND p.code IN ('risk.evaluate', 'risk.cases.investigate'))
   OR (r.code = 'AUDITOR' AND p.code IN ('risk.evaluate'))
   OR (r.code = 'ADMIN' AND p.code IN ('risk.evaluate', 'risk.rules.manage', 'risk.cases.investigate', 'risk.cases.approve', 'compliance.aml.review', 'compliance.aml.approve'))
   OR (r.code = 'SUPER_ADMIN' AND p.code IN ('risk.evaluate', 'risk.rules.manage', 'risk.cases.investigate', 'risk.cases.approve', 'compliance.aml.review', 'compliance.aml.approve'))
ON CONFLICT DO NOTHING;
