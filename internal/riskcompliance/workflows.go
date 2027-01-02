package riskcompliance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// AttachEvidence attaches an immutable, SHA-256-fingerprinted evidence record
// to a RISK_CASE, AML_CASE, or SAR.
func (s *Service) AttachEvidence(ctx context.Context, p Principal, caseScope, caseID, evidenceType, refID, summary string) (CaseEvidence, error) {
	caseScope = strings.ToUpper(strings.TrimSpace(caseScope))
	evidenceType = strings.ToUpper(strings.TrimSpace(evidenceType))
	refID = strings.TrimSpace(refID)
	summary = strings.TrimSpace(summary)
	if !isValidUUID(caseID) || refID == "" || len(summary) < 2 {
		return CaseEvidence{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "risk.cases.investigate", caseID, "", p.TenantID); err != nil {
		return CaseEvidence{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return CaseEvidence{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var caseTenantID string
	switch caseScope {
	case "RISK_CASE":
		if err := tx.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM risk.risk_cases WHERE id = $1::uuid`, caseID).Scan(&caseTenantID); err != nil {
			return CaseEvidence{}, mapPGError(err)
		}
	case "AML_CASE":
		if err := tx.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM compliance.screening_cases WHERE id = $1::uuid`, caseID).Scan(&caseTenantID); err != nil {
			return CaseEvidence{}, mapPGError(err)
		}
	case "SAR":
		if err := tx.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM compliance.suspicious_activity_reports WHERE id = $1::uuid`, caseID).Scan(&caseTenantID); err != nil {
			return CaseEvidence{}, mapPGError(err)
		}
	}
	if p.TenantID != "" && caseTenantID != "" && p.TenantID != caseTenantID {
		return CaseEvidence{}, ErrForbidden
	}

	sum := sha256.Sum256([]byte(caseScope + "|" + caseID + "|" + evidenceType + "|" + refID + "|" + summary))
	var ev CaseEvidence
	err = tx.QueryRow(ctx, `
		INSERT INTO risk.case_evidence (case_scope, case_id, evidence_type, reference_id, summary, sha256_hex, added_by)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7::uuid)
		RETURNING id::text, case_scope, case_id::text, evidence_type, reference_id, summary, sha256_hex, added_by::text, created_at`,
		caseScope, caseID, evidenceType, refID, summary, hex.EncodeToString(sum[:]), p.UserID).
		Scan(&ev.ID, &ev.CaseScope, &ev.CaseID, &ev.EvidenceType, &ev.ReferenceID, &ev.Summary, &ev.SHA256Hex, &ev.AddedBy, &ev.CreatedAt)
	if err != nil {
		return CaseEvidence{}, mapPGError(err)
	}
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "risk.evidence.attached", "case_evidence", ev.ID, map[string]any{
		"caseScope": caseScope, "caseId": caseID, "evidenceType": evidenceType, "sha256": ev.SHA256Hex,
	})
	if err := tx.Commit(ctx); err != nil {
		return CaseEvidence{}, mapPGError(err)
	}
	return ev, nil
}

// UpdateAlertStatus transitions an alert (ACKNOWLEDGED, ESCALATED, DISMISSED, RESOLVED).
func (s *Service) UpdateAlertStatus(ctx context.Context, p Principal, alertID, status, notes string) (RiskAlert, error) {
	status = strings.ToUpper(strings.TrimSpace(status))
	if !isValidUUID(alertID) {
		return RiskAlert{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "risk.cases.investigate", alertID, "", p.TenantID); err != nil {
		return RiskAlert{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return RiskAlert{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var alertTenantID string
	if err := tx.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM risk.alerts WHERE id = $1::uuid FOR UPDATE`, alertID).Scan(&alertTenantID); err != nil {
		return RiskAlert{}, mapPGError(err)
	}
	if p.TenantID != "" && alertTenantID != "" && p.TenantID != alertTenantID {
		return RiskAlert{}, ErrForbidden
	}

	var a RiskAlert
	err = tx.QueryRow(ctx, `
		UPDATE risk.alerts
		SET status = $2, resolution_notes = nullif($3,''),
		    resolved_by = CASE WHEN $2 IN ('DISMISSED','RESOLVED') THEN nullif($4,'')::uuid ELSE resolved_by END,
		    resolved_at = CASE WHEN $2 IN ('DISMISSED','RESOLVED') THEN now() ELSE resolved_at END,
		    updated_at = now()
		WHERE id = $1::uuid
		RETURNING id::text, risk_event_id::text, decision_id::text, user_id::text, severity, status, summary, coalesce(resolution_notes,''), created_at, resolved_at`,
		alertID, status, strings.TrimSpace(notes), p.UserID).
		Scan(&a.ID, &a.RiskEventID, &a.DecisionID, &a.UserID, &a.Severity, &a.Status, &a.Summary, &a.ResolutionNotes, &a.CreatedAt, &a.ResolvedAt)
	if err != nil {
		return RiskAlert{}, mapPGError(err)
	}
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "risk.alert.updated", "risk_alert", a.ID, map[string]any{"status": status, "notes": notes})
	if err := tx.Commit(ctx); err != nil {
		return RiskAlert{}, mapPGError(err)
	}
	return a, nil
}

// ProposeRiskCaseOutcome records a human analyst's proposed resolution (maker step).
func (s *Service) ProposeRiskCaseOutcome(ctx context.Context, p Principal, caseID, proposedDecision, notes string) (RiskCase, error) {
	proposedDecision = strings.ToUpper(strings.TrimSpace(proposedDecision))
	notes = strings.TrimSpace(notes)
	if !isValidUUID(caseID) || notes == "" {
		return RiskCase{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "risk.cases.investigate", caseID, "", p.TenantID); err != nil {
		return RiskCase{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return RiskCase{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var caseTenantID string
	if err := tx.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM risk.risk_cases WHERE id = $1::uuid FOR UPDATE`, caseID).Scan(&caseTenantID); err != nil {
		return RiskCase{}, mapPGError(err)
	}
	if p.TenantID != "" && caseTenantID != "" && p.TenantID != caseTenantID {
		return RiskCase{}, ErrForbidden
	}

	var rc RiskCase
	err = tx.QueryRow(ctx, `
		UPDATE risk.risk_cases
		SET status = 'PENDING_CHECKER', proposed_decision = $2, maker_user_id = $3::uuid,
		    investigation_notes = $4, updated_at = now()
		WHERE id = $1::uuid AND status IN ('OPEN', 'INVESTIGATING')
		RETURNING id::text, case_number, coalesce(alert_id::text,''), decision_id::text, user_id::text,
		          case_type, risk_score, status, coalesce(proposed_decision,''), coalesce(maker_user_id::text,''),
		          investigation_notes, created_at`,
		caseID, proposedDecision, p.UserID, notes).
		Scan(&rc.ID, &rc.CaseNumber, &rc.AlertID, &rc.DecisionID, &rc.UserID, &rc.CaseType, &rc.RiskScore,
			&rc.Status, &rc.ProposedDecision, &rc.MakerUserID, &rc.InvestigationNotes, &rc.CreatedAt)
	if err != nil {
		return RiskCase{}, mapPGError(err)
	}
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "risk.case.proposed", "risk_case", rc.ID, map[string]any{"proposedDecision": proposedDecision})
	if err := tx.Commit(ctx); err != nil {
		return RiskCase{}, mapPGError(err)
	}
	return rc, nil
}

// ApproveRiskCaseOutcome performs maker-checker approval of a risk investigation
// case, writes a new immutable risk.risk_decisions record with the human reviewer,
// and opens an AML screening case automatically if escalated to ESCALATED_AML.
func (s *Service) ApproveRiskCaseOutcome(ctx context.Context, p Principal, caseID, checkerNotes string) (RiskCase, error) {
	if !isValidUUID(caseID) {
		return RiskCase{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "risk.cases.approve", caseID, "", p.TenantID); err != nil {
		return RiskCase{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return RiskCase{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var makerID, status, proposed, origDecisionID, userID, tenantID string
	var riskScore int
	err = tx.QueryRow(ctx, `
		SELECT coalesce(maker_user_id::text,''), status, coalesce(proposed_decision,''),
		       decision_id::text, user_id::text, coalesce(tenant_id::text,''), risk_score
		FROM risk.risk_cases WHERE id = $1::uuid FOR UPDATE`, caseID).
		Scan(&makerID, &status, &proposed, &origDecisionID, &userID, &tenantID, &riskScore)
	if err != nil {
		return RiskCase{}, mapPGError(err)
	}
	if p.TenantID != "" && tenantID != "" && p.TenantID != tenantID {
		return RiskCase{}, ErrForbidden
	}
	if status != "PENDING_CHECKER" || proposed == "" {
		return RiskCase{}, ErrConflict
	}
	if makerID == p.UserID {
		return RiskCase{}, ErrMakerCheckerConflict
	}

	// Copy original applied_rules and append case evidence into a new immutable human-reviewed decision.
	var riskEventID string
	var appliedRaw, evidenceRaw []byte
	if err := tx.QueryRow(ctx, `SELECT risk_event_id::text, applied_rules, evidence_references FROM risk.risk_decisions WHERE id = $1::uuid`, origDecisionID).
		Scan(&riskEventID, &appliedRaw, &evidenceRaw); err != nil {
		return RiskCase{}, mapPGError(err)
	}

	finalDecision := ActionAllow
	switch proposed {
	case "CONFIRMED_FRAUD":
		finalDecision = ActionBlock
	case "ESCALATED_AML":
		finalDecision = ActionEscalatedAML
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO risk.risk_decisions
		    (risk_event_id, user_id, tenant_id, risk_score, applied_rules, evidence_references,
		     ai_bypass_blocked, reviewer_user_id, final_decision, decision_notes)
		VALUES ($1::uuid, $2::uuid, nullif($3,'')::uuid, $4, $5::jsonb, $6::jsonb, true, $7::uuid, $8, $9)`,
		riskEventID, userID, tenantID, riskScore, string(appliedRaw), string(evidenceRaw),
		p.UserID, finalDecision, strings.TrimSpace(checkerNotes)); err != nil {
		return RiskDecisionError(err)
	}

	var rc RiskCase
	err = tx.QueryRow(ctx, `
		UPDATE risk.risk_cases
		SET status = $2, checker_user_id = $3::uuid, closed_at = now(), updated_at = now()
		WHERE id = $1::uuid
		RETURNING id::text, case_number, coalesce(alert_id::text,''), decision_id::text, user_id::text,
		          case_type, risk_score, status, coalesce(proposed_decision,''), coalesce(maker_user_id::text,''),
		          coalesce(checker_user_id::text,''), investigation_notes, created_at, closed_at`,
		caseID, proposed, p.UserID).
		Scan(&rc.ID, &rc.CaseNumber, &rc.AlertID, &rc.DecisionID, &rc.UserID, &rc.CaseType, &rc.RiskScore,
			&rc.Status, &rc.ProposedDecision, &rc.MakerUserID, &rc.CheckerUserID, &rc.InvestigationNotes, &rc.CreatedAt, &rc.ClosedAt)
	if err != nil {
		return RiskCase{}, mapPGError(err)
	}

	if proposed == "ESCALATED_AML" {
		if err := tx.QueryRow(ctx, `
			INSERT INTO compliance.screening_cases (case_number, risk_case_id, user_id, tenant_id, trigger_reason, risk_score, status)
			VALUES ($1, $2::uuid, $3::uuid, nullif($4,'')::uuid, $5, $6, 'OPEN')
			RETURNING id::text`,
			generateReference("AML"), rc.ID, userID, tenantID, "Escalated from risk case "+rc.CaseNumber, riskScore).
			Scan(&rc.EscalatedAMLCaseID); err != nil {
			return RiskCase{}, mapPGError(err)
		}
	}

	_ = writeOutbox(ctx, tx, "risk_case", rc.ID, "risk.case.decided", rc)
	_ = writeAudit(ctx, tx, p.UserID, tenantID, "risk.case.decided", "risk_case", rc.ID, map[string]any{
		"outcome": rc.Status, "escalatedAmlCaseId": rc.EscalatedAMLCaseID,
	})
	if err := tx.Commit(ctx); err != nil {
		return RiskCase{}, mapPGError(err)
	}
	return rc, nil
}

func RiskDecisionError(err error) (RiskCase, error) { return RiskCase{}, mapPGError(err) }

// ProposeAMLOutcome submits a compliance analyst's maker recommendation on an AML case.
func (s *Service) ProposeAMLOutcome(ctx context.Context, p Principal, amlCaseID, proposedOutcome, notes string) (AMLScreeningCase, error) {
	proposedOutcome = strings.ToUpper(strings.TrimSpace(proposedOutcome))
	notes = strings.TrimSpace(notes)
	if !isValidUUID(amlCaseID) || notes == "" {
		return AMLScreeningCase{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "compliance.aml.review", amlCaseID, "", p.TenantID); err != nil {
		return AMLScreeningCase{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return AMLScreeningCase{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var amlTenantID string
	if err := tx.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM compliance.screening_cases WHERE id = $1::uuid FOR UPDATE`, amlCaseID).Scan(&amlTenantID); err != nil {
		return AMLScreeningCase{}, mapPGError(err)
	}
	if p.TenantID != "" && amlTenantID != "" && p.TenantID != amlTenantID {
		return AMLScreeningCase{}, ErrForbidden
	}

	var out AMLScreeningCase
	err = tx.QueryRow(ctx, `
		UPDATE compliance.screening_cases
		SET status = 'PENDING_APPROVAL', proposed_outcome = $2, maker_user_id = $3::uuid,
		    review_notes = $4, updated_at = now()
		WHERE id = $1::uuid AND status IN ('OPEN', 'UNDER_REVIEW')
		RETURNING id::text, case_number, coalesce(risk_case_id::text,''), user_id::text, trigger_reason,
		          risk_score, status, coalesce(proposed_outcome,''), coalesce(maker_user_id::text,''), review_notes, created_at`,
		amlCaseID, proposedOutcome, p.UserID, notes).
		Scan(&out.ID, &out.CaseNumber, &out.RiskCaseID, &out.UserID, &out.TriggerReason,
			&out.RiskScore, &out.Status, &out.ProposedOutcome, &out.MakerUserID, &out.ReviewNotes, &out.CreatedAt)
	if err != nil {
		return AMLScreeningCase{}, mapPGError(err)
	}
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "compliance.aml.proposed", "aml_case", out.ID, map[string]any{"proposedOutcome": proposedOutcome})
	if err := tx.Commit(ctx); err != nil {
		return AMLScreeningCase{}, mapPGError(err)
	}
	return out, nil
}

// ApproveAMLOutcome completes maker-checker compliance review on an AML screening case.
func (s *Service) ApproveAMLOutcome(ctx context.Context, p Principal, amlCaseID string) (AMLScreeningCase, error) {
	if !isValidUUID(amlCaseID) {
		return AMLScreeningCase{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "compliance.aml.approve", amlCaseID, "", p.TenantID); err != nil {
		return AMLScreeningCase{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return AMLScreeningCase{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var makerID, status, proposed, amlTenantID string
	if err := tx.QueryRow(ctx, `SELECT coalesce(maker_user_id::text,''), status, coalesce(proposed_outcome,''), coalesce(tenant_id::text,'') FROM compliance.screening_cases WHERE id = $1::uuid FOR UPDATE`, amlCaseID).
		Scan(&makerID, &status, &proposed, &amlTenantID); err != nil {
		return AMLScreeningCase{}, mapPGError(err)
	}
	if p.TenantID != "" && amlTenantID != "" && p.TenantID != amlTenantID {
		return AMLScreeningCase{}, ErrForbidden
	}
	if status != "PENDING_APPROVAL" || proposed == "" {
		return AMLScreeningCase{}, ErrConflict
	}
	if makerID == p.UserID {
		return AMLScreeningCase{}, ErrMakerCheckerConflict
	}

	var out AMLScreeningCase
	err = tx.QueryRow(ctx, `
		UPDATE compliance.screening_cases
		SET status = $2, checker_user_id = $3::uuid, decided_at = now(), updated_at = now()
		WHERE id = $1::uuid
		RETURNING id::text, case_number, coalesce(risk_case_id::text,''), user_id::text, trigger_reason,
		          risk_score, status, coalesce(proposed_outcome,''), coalesce(maker_user_id::text,''),
		          coalesce(checker_user_id::text,''), review_notes, created_at, decided_at`,
		amlCaseID, proposed, p.UserID).
		Scan(&out.ID, &out.CaseNumber, &out.RiskCaseID, &out.UserID, &out.TriggerReason,
			&out.RiskScore, &out.Status, &out.ProposedOutcome, &out.MakerUserID,
			&out.CheckerUserID, &out.ReviewNotes, &out.CreatedAt, &out.DecidedAt)
	if err != nil {
		return AMLScreeningCase{}, mapPGError(err)
	}
	_ = writeOutbox(ctx, tx, "aml_case", out.ID, "compliance.aml.decided", out)
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "compliance.aml.decided", "aml_case", out.ID, map[string]any{"outcome": out.Status})
	if err := tx.Commit(ctx); err != nil {
		return AMLScreeningCase{}, mapPGError(err)
	}
	return out, nil
}

// DraftSAR creates a Suspicious Activity Report linked to an AML case and a
// specific versioned regulatory reporting adapter.
func (s *Service) DraftSAR(ctx context.Context, p Principal, screeningCaseID string, amount int64, currency, narrative, adapterCode, adapterVersion string, evRefs []EvidenceReference) (SuspiciousActivityReport, error) {
	if !isValidUUID(screeningCaseID) || amount < 0 || len(strings.TrimSpace(narrative)) < 10 {
		return SuspiciousActivityReport{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "compliance.aml.review", screeningCaseID, "", p.TenantID); err != nil {
		return SuspiciousActivityReport{}, err
	}
	if adapterCode == "" {
		adapterCode = "SANDBOX_REG_SAR"
	}
	if adapterVersion == "" {
		adapterVersion = "1.0.0"
	}
	adapter, err := s.adapters.Get(adapterCode, adapterVersion)
	if err != nil {
		return SuspiciousActivityReport{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SuspiciousActivityReport{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var userID, tenantID string
	if err := tx.QueryRow(ctx, `SELECT user_id::text, coalesce(tenant_id::text,'') FROM compliance.screening_cases WHERE id = $1::uuid`, screeningCaseID).
		Scan(&userID, &tenantID); err != nil {
		return SuspiciousActivityReport{}, mapPGError(err)
	}
	if p.TenantID != "" && tenantID != "" && p.TenantID != tenantID {
		return SuspiciousActivityReport{}, ErrForbidden
	}
	evRaw, _ := json.Marshal(evRefs)
	if evRefs == nil {
		evRaw = []byte("[]")
	}

	var sar SuspiciousActivityReport
	err = tx.QueryRow(ctx, `
		INSERT INTO compliance.suspicious_activity_reports
		    (report_number, screening_case_id, user_id, tenant_id, suspicious_amount, currency, narrative,
		     evidence_references, adapter_code, adapter_version, schema_version, status, maker_user_id)
		VALUES
		    ($1, $2::uuid, $3::uuid, nullif($4,'')::uuid, $5, $6, $7, $8::jsonb, $9, $10, $11, 'PENDING_APPROVAL', $12::uuid)
		RETURNING id::text, report_number, screening_case_id::text, user_id::text, suspicious_amount, trim(currency),
		          narrative, adapter_code, adapter_version, schema_version, status, maker_user_id::text, created_at`,
		generateReference("SAR"), screeningCaseID, userID, tenantID, amount, strings.ToUpper(strings.TrimSpace(currency)),
		strings.TrimSpace(narrative), string(evRaw), adapter.Code(), adapter.Version(), adapter.SchemaVersion(), p.UserID).
		Scan(&sar.ID, &sar.ReportNumber, &sar.ScreeningCaseID, &sar.UserID, &sar.SuspiciousAmount, &sar.Currency,
			&sar.Narrative, &sar.AdapterCode, &sar.AdapterVersion, &sar.SchemaVersion, &sar.Status, &sar.MakerUserID, &sar.CreatedAt)
	if err != nil {
		return SuspiciousActivityReport{}, mapPGError(err)
	}
	sar.EvidenceReferences = evRefs
	_ = writeAudit(ctx, tx, p.UserID, tenantID, "compliance.sar.drafted", "sar", sar.ID, map[string]any{
		"reportNumber": sar.ReportNumber, "adapter": adapter.Code() + "@" + adapter.Version(),
	})
	if err := tx.Commit(ctx); err != nil {
		return SuspiciousActivityReport{}, mapPGError(err)
	}
	return sar, nil
}

// ApproveAndSubmitSAR performs maker-checker approval and files the SAR through
// its configured versioned RegulatoryReportAdapter.
func (s *Service) ApproveAndSubmitSAR(ctx context.Context, p Principal, sarID string) (SuspiciousActivityReport, error) {
	if !isValidUUID(sarID) {
		return SuspiciousActivityReport{}, ErrInvalidInput
	}
	if err := s.requirePermission(ctx, p, "compliance.aml.approve", sarID, "", p.TenantID); err != nil {
		return SuspiciousActivityReport{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SuspiciousActivityReport{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var sar SuspiciousActivityReport
	var evRaw []byte
	var tenantID string
	err = tx.QueryRow(ctx, `
		SELECT id::text, report_number, screening_case_id::text, user_id::text, coalesce(tenant_id::text,''),
		       suspicious_amount, trim(currency), narrative, evidence_references,
		       adapter_code, adapter_version, schema_version, status, maker_user_id::text, created_at
		FROM compliance.suspicious_activity_reports
		WHERE id = $1::uuid
		FOR UPDATE`, sarID).
		Scan(&sar.ID, &sar.ReportNumber, &sar.ScreeningCaseID, &sar.UserID, &tenantID,
			&sar.SuspiciousAmount, &sar.Currency, &sar.Narrative, &evRaw,
			&sar.AdapterCode, &sar.AdapterVersion, &sar.SchemaVersion, &sar.Status, &sar.MakerUserID, &sar.CreatedAt)
	if err != nil {
		return SuspiciousActivityReport{}, mapPGError(err)
	}
	if p.TenantID != "" && tenantID != "" && p.TenantID != tenantID {
		return SuspiciousActivityReport{}, ErrForbidden
	}
	if sar.Status != "PENDING_APPROVAL" {
		return SuspiciousActivityReport{}, ErrConflict
	}
	if sar.MakerUserID == p.UserID {
		return SuspiciousActivityReport{}, ErrMakerCheckerConflict
	}
	_ = json.Unmarshal(evRaw, &sar.EvidenceReferences)
	sar.CheckerUserID = p.UserID

	adapter, err := s.adapters.Get(sar.AdapterCode, sar.AdapterVersion)
	if err != nil {
		return SuspiciousActivityReport{}, err
	}
	subRes, err := adapter.FormatAndSubmit(ctx, sar)
	if err != nil {
		return SuspiciousActivityReport{}, err
	}

	err = tx.QueryRow(ctx, `
		UPDATE compliance.suspicious_activity_reports
		SET status = 'SUBMITTED', checker_user_id = $2::uuid, submission_reference = $3,
		    payload_sha256 = $4, submitted_at = $5, updated_at = now()
		WHERE id = $1::uuid
		RETURNING status, submission_reference, payload_sha256, submitted_at`,
		sar.ID, p.UserID, subRes.SubmissionReference, subRes.PayloadSHA256, subRes.SubmittedAt).
		Scan(&sar.Status, &sar.SubmissionReference, &sar.PayloadSHA256, &sar.SubmittedAt)
	if err != nil {
		return SuspiciousActivityReport{}, mapPGError(err)
	}
	_ = writeOutbox(ctx, tx, "sar", sar.ID, "compliance.sar.submitted", sar)
	_ = writeAudit(ctx, tx, p.UserID, tenantID, "compliance.sar.submitted", "sar", sar.ID, map[string]any{
		"reportNumber": sar.ReportNumber, "submissionRef": sar.SubmissionReference, "adapterVersion": sar.AdapterVersion,
	})
	if err := tx.Commit(ctx); err != nil {
		return SuspiciousActivityReport{}, mapPGError(err)
	}
	return sar, nil
}
