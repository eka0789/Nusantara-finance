package riskcompliance

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/money"
)

type Service struct {
	db       *pgxpool.Pool
	auth     Authorizer
	aiScorer AdvisoryAIScorer
	adapters *RegulatoryAdapterRegistry
}

func NewService(db *pgxpool.Pool, auth Authorizer, aiScorer AdvisoryAIScorer, adapters *RegulatoryAdapterRegistry) (*Service, error) {
	if db == nil {
		return nil, errors.New("riskcompliance database pool is required")
	}
	if adapters == nil {
		adapters = NewRegulatoryAdapterRegistry()
	}
	return &Service{db: db, auth: auth, aiScorer: aiScorer, adapters: adapters}, nil
}

// ListRules returns all configured risk rules ordered by priority.
func (s *Service) ListRules(ctx context.Context, p Principal) ([]RiskRule, error) {
	if err := s.requirePermission(ctx, p, "risk.evaluate", "", "", p.TenantID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
		SELECT id::text, code, name, rule_type, condition_config, score_weight, action, priority, version, active
		FROM risk.risk_rules
		ORDER BY priority ASC, code ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RiskRule, 0)
	for rows.Next() {
		var r RiskRule
		if err := rows.Scan(&r.ID, &r.Code, &r.Name, &r.RuleType, &r.ConditionConfig, &r.ScoreWeight, &r.Action, &r.Priority, &r.Version, &r.Active); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// EvaluateTransactionRisk executes deterministic risk rules (amount threshold,
// 1h velocity, 24h volume velocity, structuring, device trust, watchlist),
// incorporates optional policy-constrained advisory AI, persists an immutable
// risk.risk_decisions record with all 7 required audit fields, and opens alerts
// and fraud investigation cases when thresholds are breached.
func (s *Service) EvaluateTransactionRisk(ctx context.Context, p Principal, req EvaluateRiskRequest) (RiskDecision, error) {
	if err := s.requirePermission(ctx, p, "risk.evaluate", "", "", p.TenantID); err != nil {
		return RiskDecision{}, err
	}
	if !isValidUUID(req.UserID) || strings.TrimSpace(req.TransactionReference) == "" || req.Amount < 0 {
		return RiskDecision{}, ErrInvalidInput
	}
	spec, err := money.LookupCurrency(req.Currency)
	if err != nil {
		return RiskDecision{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return RiskDecision{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// 1. Check device trust from identity.devices.
	deviceTrusted := false
	if isValidUUID(req.DeviceID) {
		_ = tx.QueryRow(ctx, `
			SELECT trusted_at IS NOT NULL AND revoked_at IS NULL
			FROM identity.devices
			WHERE id = $1::uuid AND user_id = $2::uuid`, req.DeviceID, req.UserID).Scan(&deviceTrusted)
	}

	// 2. Compute sliding-window velocity & structuring signals before inserting current event.
	var count1h int
	var vol24h int64
	_ = tx.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE occurred_at >= now() - interval '1 hour'),
			COALESCE(SUM(amount) FILTER (WHERE occurred_at >= now() - interval '24 hours' AND currency = $2), 0)
		FROM risk.risk_events
		WHERE user_id = $1::uuid`, req.UserID, spec.Code).Scan(&count1h, &vol24h)
	count1h++ // include current transaction
	vol24h += req.Amount

	// 3. Persist risk event.
	metaRaw, _ := json.Marshal(nonNilMap(req.Metadata))
	var eventID string
	err = tx.QueryRow(ctx, `
		INSERT INTO risk.risk_events
		    (event_type, user_id, tenant_id, account_id, wallet_id, transaction_reference,
		     amount, currency, device_id, device_trusted, watchlist_hit, metadata)
		VALUES
		    ($1, $2::uuid, nullif($3,'')::uuid, nullif($4,'')::uuid, nullif($5,'')::uuid, $6,
		     $7, $8, nullif($9,'')::uuid, $10, $11, $12::jsonb)
		RETURNING id::text`,
		req.EventType, req.UserID, p.TenantID, req.AccountID, req.WalletID, req.TransactionReference,
		req.Amount, spec.Code, req.DeviceID, deviceTrusted, req.WatchlistHit, string(metaRaw)).Scan(&eventID)
	if err != nil {
		return RiskDecision{}, mapPGError(err)
	}

	// 4. Load active rules and evaluate deterministically.
	rRows, err := tx.Query(ctx, `
		SELECT code, name, rule_type, condition_config, score_weight, action, version
		FROM risk.risk_rules
		WHERE active = true
		ORDER BY priority ASC, code ASC`)
	if err != nil {
		return RiskDecision{}, err
	}
	type ruleRow struct {
		code, name, ruleType, action string
		cfg                          []byte
		weight, version              int
	}
	var rules []ruleRow
	for rRows.Next() {
		var rr ruleRow
		if err := rRows.Scan(&rr.code, &rr.name, &rr.ruleType, &rr.cfg, &rr.weight, &rr.action, &rr.version); err != nil {
			rRows.Close()
			return RiskDecision{}, err
		}
		rules = append(rules, rr)
	}
	rRows.Close()

	applied := make([]AppliedRule, 0)
	evidence := []EvidenceReference{
		{Kind: "TRANSACTION", Reference: req.TransactionReference, Detail: fmt.Sprintf("amount=%d %s", req.Amount, spec.Code)},
		{Kind: "VELOCITY_METRICS", Reference: eventID, Detail: fmt.Sprintf("count1h=%d vol24h=%d", count1h, vol24h)},
		{Kind: "DEVICE_CHECK", Reference: req.DeviceID, Detail: fmt.Sprintf("trusted=%v", deviceTrusted)},
	}
	detScore := 0
	detAction := ActionAllow

	for _, r := range rules {
		var cfg map[string]any
		_ = json.Unmarshal(r.cfg, &cfg)
		matched := false
		reason := ""

		switch r.ruleType {
		case "AMOUNT_THRESHOLD":
			ruleCCY, _ := cfg["currency"].(string)
			minAmt := int64FromAny(cfg["minAmount"])
			if (ruleCCY == "" || ruleCCY == spec.Code) && req.Amount >= minAmt {
				matched = true
				reason = fmt.Sprintf("amount %d >= threshold %d", req.Amount, minAmt)
			}
		case "VELOCITY_1H":
			maxCnt := int(int64FromAny(cfg["maxCount"]))
			if maxCnt > 0 && count1h >= maxCnt {
				matched = true
				reason = fmt.Sprintf("1h tx count %d >= %d", count1h, maxCnt)
			}
		case "VELOCITY_24H_VOLUME":
			ruleCCY, _ := cfg["currency"].(string)
			maxAmt := int64FromAny(cfg["maxAmount"])
			if (ruleCCY == "" || ruleCCY == spec.Code) && maxAmt > 0 && vol24h >= maxAmt {
				matched = true
				reason = fmt.Sprintf("24h volume %d >= %d", vol24h, maxAmt)
			}
		case "DEVICE_UNTRUSTED":
			if !deviceTrusted {
				matched = true
				reason = "device is untrusted or unregistered"
			}
		case "STRUCTURING":
			ruleCCY, _ := cfg["currency"].(string)
			minAmt := int64FromAny(cfg["minAmount"])
			maxAmt := int64FromAny(cfg["maxAmount"])
			minCnt := int(int64FromAny(cfg["minCount24h"]))
			if (ruleCCY == "" || ruleCCY == spec.Code) && req.Amount >= minAmt && req.Amount <= maxAmt {
				var nearCount int
				_ = tx.QueryRow(ctx, `
					SELECT COUNT(*) FROM risk.risk_events
					WHERE user_id = $1::uuid AND currency = $2 AND amount BETWEEN $3 AND $4
					  AND occurred_at >= now() - interval '24 hours'`,
					req.UserID, spec.Code, minAmt, maxAmt).Scan(&nearCount)
				if nearCount >= minCnt {
					matched = true
					reason = fmt.Sprintf("%d transactions in structuring band [%d..%d] within 24h", nearCount, minAmt, maxAmt)
				}
			}
		case "WATCHLIST_MATCH":
			if req.WatchlistHit {
				matched = true
				reason = "watchlist/sanctions indicator triggered"
				evidence = append(evidence, EvidenceReference{Kind: "WATCHLIST_HIT", Reference: req.UserID, Detail: "subject matched watchlist signal"})
			}
		}

		if matched {
			applied = append(applied, AppliedRule{
				Code: r.code, Version: r.version, RuleType: r.ruleType,
				ScoreWeight: r.weight, Action: r.action, Reason: reason,
			})
			detScore += r.weight
			if actionSeverityRank(r.action) > actionSeverityRank(detAction) {
				detAction = r.action
			}
		}
	}
	if detScore > 1000 {
		detScore = 1000
	}

	// 5. Consult optional advisory AI under strict non-bypass policy constraint.
	var aiOut *AIAdvisoryOutput
	if s.aiScorer != nil {
		if advised, aErr := s.aiScorer.Advise(ctx, req, detScore, detAction); aErr == nil {
			aiOut = &advised
		}
	}
	finalScore, finalAction := EnforceAIPolicyConstraint(detScore, detAction, aiOut)

	appliedRaw, _ := json.Marshal(applied)
	evidenceRaw, _ := json.Marshal(evidence)
	aiRaw := []byte("{}")
	if aiOut != nil {
		aiRaw, _ = json.Marshal(aiOut)
	}

	// 6. Persist immutable risk.risk_decisions record.
	var dec RiskDecision
	err = tx.QueryRow(ctx, `
		INSERT INTO risk.risk_decisions
		    (risk_event_id, user_id, tenant_id, risk_score, applied_rules, evidence_references,
		     ai_advisory, ai_bypass_blocked, final_decision, decision_notes)
		VALUES
		    ($1::uuid, $2::uuid, nullif($3,'')::uuid, $4, $5::jsonb, $6::jsonb, $7::jsonb, true, $8, $9)
		RETURNING id::text, risk_event_id::text, user_id::text, risk_score, ai_bypass_blocked, final_decision, decision_notes, decided_at`,
		eventID, req.UserID, p.TenantID, finalScore, string(appliedRaw), string(evidenceRaw),
		string(aiRaw), finalAction, fmt.Sprintf("Automated rules evaluation (%d rules matched)", len(applied))).
		Scan(&dec.ID, &dec.RiskEventID, &dec.UserID, &dec.RiskScore, &dec.AIBypassBlocked, &dec.FinalDecision, &dec.DecisionNotes, &dec.DecidedAt)
	if err != nil {
		return RiskDecision{}, mapPGError(err)
	}
	dec.AppliedRules = applied
	dec.EvidenceReferences = evidence
	dec.AIAdvisory = aiOut

	// 7. Create alert & investigation case automatically when risk warrants human attention.
	if finalAction != ActionAllow {
		severity := "MEDIUM"
		switch finalAction {
		case ActionHoldForReview:
			severity = "HIGH"
		case ActionBlock, ActionEscalatedAML:
			severity = "CRITICAL"
		}
		summary := fmt.Sprintf("Risk %s (score=%d) on %s (%d %s)", finalAction, finalScore, req.TransactionReference, req.Amount, spec.Code)
		if err := tx.QueryRow(ctx, `
			INSERT INTO risk.alerts (risk_event_id, decision_id, user_id, tenant_id, severity, status, summary)
			VALUES ($1::uuid, $2::uuid, $3::uuid, nullif($4,'')::uuid, $5, 'OPEN', $6)
			RETURNING id::text`,
			eventID, dec.ID, req.UserID, p.TenantID, severity, summary).Scan(&dec.AlertID); err != nil {
			return RiskDecision{}, mapPGError(err)
		}

		if finalAction == ActionHoldForReview || finalAction == ActionBlock {
			caseType := "FRAUD_INVESTIGATION"
			if req.WatchlistHit {
				caseType = "SUSPICIOUS_ACTIVITY"
			}
			if err := tx.QueryRow(ctx, `
				INSERT INTO risk.risk_cases (case_number, alert_id, decision_id, user_id, tenant_id, case_type, risk_score, status)
				VALUES ($1, $2::uuid, $3::uuid, $4::uuid, nullif($5,'')::uuid, $6, $7, 'OPEN')
				RETURNING id::text`,
				generateReference("RSK"), dec.AlertID, dec.ID, req.UserID, p.TenantID, caseType, finalScore).Scan(&dec.RiskCaseID); err != nil {
				return RiskDecision{}, mapPGError(err)
			}
		}
	}

	_ = writeOutbox(ctx, tx, "risk_decision", dec.ID, "risk.decision.recorded", dec)
	_ = writeAudit(ctx, tx, p.UserID, p.TenantID, "risk.decision.recorded", "risk_decision", dec.ID, map[string]any{
		"riskScore": dec.RiskScore, "finalDecision": dec.FinalDecision, "appliedRuleCount": len(applied),
		"aiBypassBlocked": dec.AIBypassBlocked,
	})
	if err := tx.Commit(ctx); err != nil {
		return RiskDecision{}, mapPGError(err)
	}
	return dec, nil
}

// --- Shared helpers ---

func (s *Service) requirePermission(ctx context.Context, p Principal, perm, resourceID, ownerID, tenantID string) error {
	if p.UserID == "" {
		return ErrForbidden
	}
	if s.auth == nil {
		// Fail closed for tenant-scoped principals when no authorizer is wired;
		// only legacy unit/system principals without a tenant stay allowed.
		if p.TenantID != "" {
			return ErrForbidden
		}
		return nil
	}
	ok, err := s.auth.HasPermission(ctx, p, perm, resourceID, ownerID, tenantID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func writeAudit(ctx context.Context, tx pgx.Tx, actorID, tenantID, eventType, resourceType, resourceID string, meta map[string]any) error {
	raw, _ := json.Marshal(nonNilMap(meta))
	_, err := tx.Exec(ctx, `
		INSERT INTO audit.events (actor_user_id, tenant_id, event_type, resource_type, resource_id, metadata)
		VALUES (nullif($1,'')::uuid, nullif($2,'')::uuid, $3, $4, $5, $6::jsonb)`,
		actorID, tenantID, eventType, resourceType, resourceID, string(raw))
	return err
}

func writeOutbox(ctx context.Context, tx pgx.Tx, aggType, aggID, eventType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO platform.outbox_events (aggregate_type, aggregate_id, event_type, payload)
		VALUES ($1, $2, $3, $4::jsonb)`, aggType, aggID, eventType, string(raw))
	return err
}

func generateReference(prefix string) string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000_000_000))
	return fmt.Sprintf("%s-%s-%012d", prefix, time.Now().UTC().Format("20060102"), n.Int64())
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func isValidUUID(s string) bool {
	_, err := uuid.Parse(strings.TrimSpace(s))
	return err == nil
}

func int64FromAny(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	default:
		return 0
	}
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return fmt.Errorf("%w: %s", ErrConflict, pgErr.ConstraintName)
		case "23503", "23514":
			return fmt.Errorf("%w: %s", ErrInvalidInput, pgErr.ConstraintName)
		}
	}
	return err
}
