-- Roll back Phase 8 Risk and Compliance cleanly without CASCADE.

DELETE FROM identity.role_permissions rp
USING identity.permissions p
WHERE rp.permission_id = p.id
  AND p.code IN (
      'risk.evaluate', 'risk.rules.manage', 'risk.cases.investigate',
      'risk.cases.approve', 'compliance.aml.review', 'compliance.aml.approve'
  );

DELETE FROM identity.permissions
WHERE code IN (
    'risk.evaluate', 'risk.rules.manage', 'risk.cases.investigate',
    'risk.cases.approve', 'compliance.aml.review', 'compliance.aml.approve'
);

DROP TABLE IF EXISTS compliance.suspicious_activity_reports;
DROP TABLE IF EXISTS compliance.screening_cases;

DROP TRIGGER IF EXISTS case_evidence_immutable ON risk.case_evidence;
DROP FUNCTION IF EXISTS risk.prevent_evidence_mutation();
DROP TABLE IF EXISTS risk.case_evidence;

DROP TABLE IF EXISTS risk.risk_cases;
DROP TABLE IF EXISTS risk.alerts;

DROP TRIGGER IF EXISTS risk_decisions_immutable ON risk.risk_decisions;
DROP FUNCTION IF EXISTS risk.prevent_decision_mutation();
DROP TABLE IF EXISTS risk.risk_decisions;

DROP TABLE IF EXISTS risk.risk_events;
DROP TABLE IF EXISTS risk.risk_rules;
