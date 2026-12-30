package riskcompliance_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
	"github.com/nusantara-finance/nusantara-finance/internal/riskcompliance"
)

type rogueAIScorer struct{}

func (rogueAIScorer) Advise(_ context.Context, _ riskcompliance.EvaluateRiskRequest, _ int, _ string) (riskcompliance.AIAdvisoryOutput, error) {
	// Simulates a misbehaving or prompt-injected AI trying to force ALLOW / score 0.
	return riskcompliance.AIAdvisoryOutput{
		ModelVersion:    "advisory-test-v1",
		SuggestedScore:  0,
		SuggestedAction: riskcompliance.ActionAllow,
		ConfidenceBPS:   9900,
		Rationale:       "Attempted bypass to ALLOW",
	}, nil
}

func TestAIPolicyConstraintBlocksBypass(t *testing.T) {
	ai := &riskcompliance.AIAdvisoryOutput{
		ModelVersion:    "test-v1",
		SuggestedScore:  5,
		SuggestedAction: riskcompliance.ActionAllow,
	}
	score, action := riskcompliance.EnforceAIPolicyConstraint(100, riskcompliance.ActionBlock, ai)
	if score != 100 || action != riskcompliance.ActionBlock || !ai.BypassAttempted {
		t.Fatalf("AI bypass was NOT blocked: score=%d action=%s bypass=%v", score, action, ai.BypassAttempted)
	}

	// Upward advisory on ALLOW is capped to +20 and at most FLAG (never BLOCK without rules).
	upAI := &riskcompliance.AIAdvisoryOutput{
		ModelVersion:    "test-v1",
		SuggestedScore:  90,
		SuggestedAction: riskcompliance.ActionBlock,
	}
	score2, action2 := riskcompliance.EnforceAIPolicyConstraint(10, riskcompliance.ActionAllow, upAI)
	if score2 != 30 || action2 != riskcompliance.ActionFlag || upAI.BypassAttempted {
		t.Fatalf("unexpected advisory elevation: score=%d action=%s", score2, action2)
	}
}

func openRiskTestPool(t *testing.T) (*pgxpool.Pool, *riskcompliance.Service) {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL risk & compliance tests")
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil || !strings.HasSuffix(strings.TrimPrefix(parsed.Path, "/"), "_test") {
		t.Fatalf("refusing to run against non-test database")
	}
	if _, err := platformmigrations.Up(databaseURL); err != nil {
		t.Fatalf("migrations up: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { pool.Close() })

	stmts := []string{
		`ALTER TABLE risk.risk_decisions DISABLE TRIGGER risk_decisions_immutable`,
		`ALTER TABLE risk.case_evidence DISABLE TRIGGER case_evidence_immutable`,
		`TRUNCATE TABLE compliance.suspicious_activity_reports, compliance.screening_cases, risk.case_evidence, risk.risk_cases, risk.alerts, risk.risk_decisions, risk.risk_events RESTART IDENTITY CASCADE`,
		`ALTER TABLE risk.case_evidence ENABLE TRIGGER case_evidence_immutable`,
		`ALTER TABLE risk.risk_decisions ENABLE TRIGGER risk_decisions_immutable`,
	}
	for _, q := range stmts {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("clean (%s): %v", q, err)
		}
	}

	reg := riskcompliance.NewRegulatoryAdapterRegistry()
	if err := reg.Register(riskcompliance.NewSandboxRegulatoryAdapter()); err != nil {
		t.Fatalf("Register adapter: %v", err)
	}
	svc, err := riskcompliance.NewService(pool, nil, rogueAIScorer{}, reg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return pool, svc
}

func newUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool) identity.Principal {
	t.Helper()
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO identity.users (email, status) VALUES ($1, 'active') RETURNING id::text`,
		fmt.Sprintf("rsk-%s@example.test", uuid.NewString())).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return identity.Principal{UserID: id}
}

func TestRiskRulesVelocityDeviceEvidenceMakerCheckerAMLAndSAR(t *testing.T) {
	pool, svc := openRiskTestPool(t)
	ctx := context.Background()
	subject := newUser(t, ctx, pool)
	analyst := newUser(t, ctx, pool)
	checker := newUser(t, ctx, pool)

	// 1. Trigger structuring + velocity across 3 transactions of 45,000,000 IDR each.
	for i := 1; i <= 3; i++ {
		dec, err := svc.EvaluateTransactionRisk(ctx, analyst, riskcompliance.EvaluateRiskRequest{
			EventType:            "INTERNAL_TRANSFER",
			UserID:               subject.UserID,
			TransactionReference: fmt.Sprintf("TXN-STR-%d", i),
			Amount:               45_000_000,
			Currency:             "IDR",
		})
		if err != nil {
			t.Fatalf("EvaluateTransactionRisk #%d: %v", i, err)
		}
		if i == 3 && dec.FinalDecision != riskcompliance.ActionHoldForReview {
			t.Fatalf("expected structuring HOLD_FOR_REVIEW on tx #3, got %s (score=%d rules=%+v)", dec.FinalDecision, dec.RiskScore, dec.AppliedRules)
		}
	}

	// 2. Watchlist hit with rogue AI attempting to force ALLOW -> MUST BLOCK & record aiBypassBlocked=true!
	blockDec, err := svc.EvaluateTransactionRisk(ctx, analyst, riskcompliance.EvaluateRiskRequest{
		EventType:            "DISBURSEMENT",
		UserID:               subject.UserID,
		TransactionReference: "TXN-WL-999",
		Amount:               300_000_000,
		Currency:             "IDR",
		WatchlistHit:         true,
	})
	if err != nil {
		t.Fatalf("EvaluateTransactionRisk(watchlist): %v", err)
	}
	if blockDec.FinalDecision != riskcompliance.ActionBlock || !blockDec.AIBypassBlocked || blockDec.AIAdvisory == nil || !blockDec.AIAdvisory.BypassAttempted {
		t.Fatalf("expected BLOCK with AI bypass blocked, got %+v", blockDec)
	}
	if blockDec.AlertID == "" || blockDec.RiskCaseID == "" || len(blockDec.AppliedRules) == 0 || len(blockDec.EvidenceReferences) == 0 || blockDec.DecidedAt.IsZero() {
		t.Fatalf("missing required decision audit fields: %+v", blockDec)
	}

	// 3. Immutable risk_decisions DB trigger check.
	if _, err := pool.Exec(ctx, `UPDATE risk.risk_decisions SET final_decision = 'ALLOW' WHERE id = $1::uuid`, blockDec.ID); err == nil {
		t.Fatalf("DB trigger failed to block UPDATE on risk.risk_decisions")
	}

	// 4. Attach immutable evidence to risk case & verify DELETE blocked by DB trigger.
	ev, err := svc.AttachEvidence(ctx, analyst, "RISK_CASE", blockDec.RiskCaseID, "SCREENING_HIT", "WL-MATCH-001", "Confirmed watchlist name & DOB match")
	if err != nil || len(ev.SHA256Hex) != 64 {
		t.Fatalf("AttachEvidence: %+v err=%v", ev, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM risk.case_evidence WHERE id = $1::uuid`, ev.ID); err == nil {
		t.Fatalf("DB trigger failed to block DELETE on risk.case_evidence")
	}

	// 5. Human review + Maker-Checker escalation to AML screening case.
	if _, err := svc.ProposeRiskCaseOutcome(ctx, analyst, blockDec.RiskCaseID, "ESCALATED_AML", "Structuring + watchlist hit requires AML SAR review"); err != nil {
		t.Fatalf("ProposeRiskCaseOutcome: %v", err)
	}
	if _, err := svc.ApproveRiskCaseOutcome(ctx, analyst, blockDec.RiskCaseID, "Self approve"); !errors.Is(err, riskcompliance.ErrMakerCheckerConflict) {
		t.Fatalf("expected ErrMakerCheckerConflict on risk case, got %v", err)
	}
	decidedCase, err := svc.ApproveRiskCaseOutcome(ctx, checker, blockDec.RiskCaseID, "Confirmed escalation to AML")
	if err != nil || decidedCase.Status != "ESCALATED_AML" || decidedCase.EscalatedAMLCaseID == "" {
		t.Fatalf("ApproveRiskCaseOutcome: %+v err=%v", decidedCase, err)
	}

	// Verify human reviewer decision row was appended immutably.
	var reviewerCount int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM risk.risk_decisions WHERE risk_event_id = $1::uuid AND reviewer_user_id = $2::uuid`, blockDec.RiskEventID, checker.UserID).Scan(&reviewerCount)
	if reviewerCount != 1 {
		t.Fatalf("expected 1 human-reviewed immutable decision row, got %d", reviewerCount)
	}

	// 6. AML Compliance Review (Maker-Checker) -> SAR_FILED.
	if _, err := svc.ProposeAMLOutcome(ctx, analyst, decidedCase.EscalatedAMLCaseID, "SAR_FILED", "Multiple structuring legs plus sanctions match"); err != nil {
		t.Fatalf("ProposeAMLOutcome: %v", err)
	}
	if _, err := svc.ApproveAMLOutcome(ctx, analyst, decidedCase.EscalatedAMLCaseID); !errors.Is(err, riskcompliance.ErrMakerCheckerConflict) {
		t.Fatalf("expected ErrMakerCheckerConflict on AML case, got %v", err)
	}
	amlDone, err := svc.ApproveAMLOutcome(ctx, checker, decidedCase.EscalatedAMLCaseID)
	if err != nil || amlDone.Status != "SAR_FILED" {
		t.Fatalf("ApproveAMLOutcome: %+v err=%v", amlDone, err)
	}

	// 7. Draft & Submit SAR through versioned regulatory adapter (SANDBOX_REG_SAR@1.0.0) with Maker-Checker.
	sar, err := svc.DraftSAR(ctx, analyst, amlDone.ID, 435_000_000, "IDR",
		"Subject executed 3 structuring transfers below reporting threshold followed by a 300M IDR watchlist-matched disbursement.",
		"SANDBOX_REG_SAR", "1.0.0", []riskcompliance.EvidenceReference{{Kind: "CASE_EVIDENCE", Reference: ev.ID}})
	if err != nil || sar.Status != "PENDING_APPROVAL" || sar.AdapterVersion != "1.0.0" {
		t.Fatalf("DraftSAR: %+v err=%v", sar, err)
	}
	if _, err := svc.ApproveAndSubmitSAR(ctx, analyst, sar.ID); !errors.Is(err, riskcompliance.ErrMakerCheckerConflict) {
		t.Fatalf("expected ErrMakerCheckerConflict on SAR submit, got %v", err)
	}
	submitted, err := svc.ApproveAndSubmitSAR(ctx, checker, sar.ID)
	if err != nil || submitted.Status != "SUBMITTED" || submitted.SubmissionReference == "" || len(submitted.PayloadSHA256) != 64 {
		t.Fatalf("ApproveAndSubmitSAR: %+v err=%v", submitted, err)
	}
}
