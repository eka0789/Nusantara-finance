// Package riskcompliance implements Phase 8 — Risk and Compliance:
// explainable rules engine, velocity & device checks, policy-constrained
// advisory AI, immutable risk decisions, alert/case investigation, immutable
// evidence, AML review with maker-checker, and versioned regulatory reporting.
package riskcompliance

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
)

type Principal = identity.Principal

type Authorizer interface {
	HasPermission(ctx context.Context, p Principal, permission, resourceID, ownerID, tenantID string) (bool, error)
}

var (
	ErrForbidden            = errors.New("forbidden")
	ErrNotFound             = errors.New("risk or compliance resource not found")
	ErrInvalidInput         = errors.New("invalid risk or compliance input")
	ErrConflict             = errors.New("state conflict")
	ErrMakerCheckerConflict = errors.New("checker must be distinct from maker")
	ErrAdapterNotFound      = errors.New("regulatory reporting adapter version not registered")
)

const (
	ActionAllow         = "ALLOW"
	ActionFlag          = "FLAG"
	ActionHoldForReview = "HOLD_FOR_REVIEW"
	ActionBlock         = "BLOCK"
	ActionEscalatedAML  = "ESCALATED_AML"
)

func actionSeverityRank(action string) int {
	switch action {
	case ActionAllow:
		return 0
	case ActionFlag:
		return 1
	case ActionHoldForReview:
		return 2
	case ActionBlock:
		return 3
	case ActionEscalatedAML:
		return 4
	default:
		return 0
	}
}

// AIAdvisoryOutput is strictly advisory. Policy enforcement guarantees AI can
// NEVER lower a deterministic rule score, downgrade a rule action, or bypass
// financial authorization or human compliance review.
type AIAdvisoryOutput struct {
	ModelVersion      string   `json:"modelVersion"`
	SuggestedScore    int      `json:"suggestedScore"`
	SuggestedAction   string   `json:"suggestedAction"`
	ConfidenceBPS     int      `json:"confidenceBps"`
	Rationale         string   `json:"rationale"`
	Signals           []string `json:"signals,omitempty"`
	BypassAttempted   bool     `json:"bypassAttempted"`
	PolicyEnforcedMsg string   `json:"policyEnforcedMsg,omitempty"`
}

// AdvisoryAIScorer produces non-binding advisory risk insights.
type AdvisoryAIScorer interface {
	Advise(ctx context.Context, input EvaluateRiskRequest, deterministicScore int, deterministicAction string) (AIAdvisoryOutput, error)
}

// EnforceAIPolicyConstraint guarantees AI remains strictly advisory and
// policy-constrained:
//  1. AI cannot lower the deterministic risk score.
//  2. AI cannot downgrade a deterministic rule action (e.g. BLOCK -> ALLOW).
//  3. AI can at most raise an ALLOW to FLAG (advisory escalation for human eyes),
//     never independently approve/bypass authorization or compliance holds.
func EnforceAIPolicyConstraint(detScore int, detAction string, ai *AIAdvisoryOutput) (finalScore int, finalAction string) {
	finalScore = detScore
	finalAction = detAction
	if ai == nil {
		return finalScore, finalAction
	}
	if ai.SuggestedScore < detScore || actionSeverityRank(ai.SuggestedAction) < actionSeverityRank(detAction) {
		ai.BypassAttempted = true
		ai.PolicyEnforcedMsg = "AI attempted to downgrade deterministic risk score/action; blocked by compliance policy"
		return finalScore, finalAction
	}
	// Advisory AI may add a bounded upward signal (+20 max) or elevate ALLOW -> FLAG for human review.
	if ai.SuggestedScore > detScore {
		capped := detScore + 20
		if ai.SuggestedScore < capped {
			capped = ai.SuggestedScore
		}
		if capped > 1000 {
			capped = 1000
		}
		finalScore = capped
	}
	if detAction == ActionAllow && actionSeverityRank(ai.SuggestedAction) >= actionSeverityRank(ActionFlag) {
		finalAction = ActionFlag
		ai.PolicyEnforcedMsg = "Advisory AI elevated ALLOW to FLAG for human visibility; authorization controls intact"
	}
	return finalScore, finalAction
}

type RiskRule struct {
	ID              string          `json:"id"`
	Code            string          `json:"code"`
	Name            string          `json:"name"`
	RuleType        string          `json:"ruleType"`
	ConditionConfig json.RawMessage `json:"conditionConfig"`
	ScoreWeight     int             `json:"scoreWeight"`
	Action          string          `json:"action"`
	Priority        int             `json:"priority"`
	Version         int             `json:"version"`
	Active          bool            `json:"active"`
}

type AppliedRule struct {
	Code        string `json:"code"`
	Version     int    `json:"version"`
	RuleType    string `json:"ruleType"`
	ScoreWeight int    `json:"scoreWeight"`
	Action      string `json:"action"`
	Reason      string `json:"reason"`
}

type EvidenceReference struct {
	Kind      string `json:"kind"`
	Reference string `json:"reference"`
	Detail    string `json:"detail,omitempty"`
}

type EvaluateRiskRequest struct {
	EventType            string         `json:"eventType" validate:"required,min=2,max=80"`
	UserID               string         `json:"userId" validate:"required,uuid4"`
	AccountID            string         `json:"accountId,omitempty" validate:"omitempty,uuid4"`
	WalletID             string         `json:"walletId,omitempty" validate:"omitempty,uuid4"`
	TransactionReference string         `json:"transactionReference" validate:"required,min=2,max=120"`
	Amount               int64          `json:"amount" validate:"gte=0"`
	Currency             string         `json:"currency" validate:"required,len=3"`
	DeviceID             string         `json:"deviceId,omitempty" validate:"omitempty,uuid4"`
	WatchlistHit         bool           `json:"watchlistHit"`
	Metadata             map[string]any `json:"metadata,omitempty"`
}

type RiskDecision struct {
	ID                 string              `json:"id"`
	RiskEventID        string              `json:"riskEventId"`
	UserID             string              `json:"userId"`
	RiskScore          int                 `json:"riskScore"`
	AppliedRules       []AppliedRule       `json:"appliedRules"`
	EvidenceReferences []EvidenceReference `json:"evidenceReferences"`
	AIAdvisory         *AIAdvisoryOutput   `json:"aiAdvisory,omitempty"`
	AIBypassBlocked    bool                `json:"aiBypassBlocked"`
	ReviewerUserID     string              `json:"reviewerUserId,omitempty"`
	FinalDecision      string              `json:"finalDecision"`
	DecisionNotes      string              `json:"decisionNotes,omitempty"`
	DecidedAt          time.Time           `json:"decidedAt"`
	AlertID            string              `json:"alertId,omitempty"`
	RiskCaseID         string              `json:"riskCaseId,omitempty"`
}

type RiskAlert struct {
	ID              string     `json:"id"`
	RiskEventID     string     `json:"riskEventId"`
	DecisionID      string     `json:"decisionId"`
	UserID          string     `json:"userId"`
	Severity        string     `json:"severity"`
	Status          string     `json:"status"`
	Summary         string     `json:"summary"`
	ResolutionNotes string     `json:"resolutionNotes,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	ResolvedAt      *time.Time `json:"resolvedAt,omitempty"`
}

type RiskCase struct {
	ID                 string     `json:"id"`
	CaseNumber         string     `json:"caseNumber"`
	AlertID            string     `json:"alertId,omitempty"`
	DecisionID         string     `json:"decisionId"`
	UserID             string     `json:"userId"`
	CaseType           string     `json:"caseType"`
	RiskScore          int        `json:"riskScore"`
	Status             string     `json:"status"`
	ProposedDecision   string     `json:"proposedDecision,omitempty"`
	MakerUserID        string     `json:"makerUserId,omitempty"`
	CheckerUserID      string     `json:"checkerUserId,omitempty"`
	InvestigationNotes string     `json:"investigationNotes,omitempty"`
	EscalatedAMLCaseID string     `json:"escalatedAmlCaseId,omitempty"`
	CreatedAt          time.Time  `json:"createdAt"`
	ClosedAt           *time.Time `json:"closedAt,omitempty"`
}

type CaseEvidence struct {
	ID           string    `json:"id"`
	CaseScope    string    `json:"caseScope"`
	CaseID       string    `json:"caseId"`
	EvidenceType string    `json:"evidenceType"`
	ReferenceID  string    `json:"referenceId"`
	Summary      string    `json:"summary"`
	SHA256Hex    string    `json:"sha256Hex"`
	AddedBy      string    `json:"addedBy"`
	CreatedAt    time.Time `json:"createdAt"`
}

type AMLScreeningCase struct {
	ID              string     `json:"id"`
	CaseNumber      string     `json:"caseNumber"`
	RiskCaseID      string     `json:"riskCaseId,omitempty"`
	UserID          string     `json:"userId"`
	TriggerReason   string     `json:"triggerReason"`
	RiskScore       int        `json:"riskScore"`
	Status          string     `json:"status"`
	ProposedOutcome string     `json:"proposedOutcome,omitempty"`
	MakerUserID     string     `json:"makerUserId,omitempty"`
	CheckerUserID   string     `json:"checkerUserId,omitempty"`
	ReviewNotes     string     `json:"reviewNotes,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	DecidedAt       *time.Time `json:"decidedAt,omitempty"`
}

type SuspiciousActivityReport struct {
	ID                  string              `json:"id"`
	ReportNumber        string              `json:"reportNumber"`
	ScreeningCaseID     string              `json:"screeningCaseId"`
	UserID              string              `json:"userId"`
	SuspiciousAmount    int64               `json:"suspiciousAmount"`
	Currency            string              `json:"currency"`
	Narrative           string              `json:"narrative"`
	EvidenceReferences  []EvidenceReference `json:"evidenceReferences"`
	AdapterCode         string              `json:"adapterCode"`
	AdapterVersion      string              `json:"adapterVersion"`
	SchemaVersion       string              `json:"schemaVersion"`
	Status              string              `json:"status"`
	MakerUserID         string              `json:"makerUserId"`
	CheckerUserID       string              `json:"checkerUserId,omitempty"`
	SubmissionReference string              `json:"submissionReference,omitempty"`
	PayloadSHA256       string              `json:"payloadSha256,omitempty"`
	SubmittedAt         *time.Time          `json:"submittedAt,omitempty"`
	CreatedAt           time.Time           `json:"createdAt"`
}
