package riskcompliance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// RegulatorySubmissionResult captures the versioned regulatory filing receipt.
type RegulatorySubmissionResult struct {
	SubmissionReference string
	PayloadSHA256       string
	SubmittedAt         time.Time
}

// RegulatoryReportAdapter decouples SAR/regulatory filing formats and transports
// so provider-specific reporting implementations remain configurable and versioned.
type RegulatoryReportAdapter interface {
	Code() string
	Version() string
	SchemaVersion() string
	FormatAndSubmit(ctx context.Context, sar SuspiciousActivityReport) (RegulatorySubmissionResult, error)
}

// RegulatoryAdapterRegistry resolves versioned regulatory reporting adapters by (code, version).
type RegulatoryAdapterRegistry struct {
	mu       sync.RWMutex
	adapters map[string]RegulatoryReportAdapter
}

func NewRegulatoryAdapterRegistry() *RegulatoryAdapterRegistry {
	return &RegulatoryAdapterRegistry{adapters: make(map[string]RegulatoryReportAdapter)}
}

func adapterKey(code, version string) string {
	return strings.ToUpper(strings.TrimSpace(code)) + "@" + strings.TrimSpace(version)
}

func (r *RegulatoryAdapterRegistry) Register(a RegulatoryReportAdapter) error {
	if a == nil || strings.TrimSpace(a.Code()) == "" || strings.TrimSpace(a.Version()) == "" {
		return ErrInvalidInput
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adapters[adapterKey(a.Code(), a.Version())] = a
	return nil
}

func (r *RegulatoryAdapterRegistry) Get(code, version string) (RegulatoryReportAdapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[adapterKey(code, version)]
	if !ok {
		return nil, fmt.Errorf("%w: %s@%s", ErrAdapterNotFound, code, version)
	}
	return a, nil
}

// SandboxRegulatoryAdapter is a versioned sandbox adapter for local/CI SAR
// workflow verification. Real regulator endpoints/credentials are never fabricated.
type SandboxRegulatoryAdapter struct {
	code          string
	version       string
	schemaVersion string
}

func NewSandboxRegulatoryAdapter() *SandboxRegulatoryAdapter {
	return &SandboxRegulatoryAdapter{
		code:          "SANDBOX_REG_SAR",
		version:       "1.0.0",
		schemaVersion: "SAR-JSON-1.0-SANDBOX",
	}
}

func (a *SandboxRegulatoryAdapter) Code() string          { return a.code }
func (a *SandboxRegulatoryAdapter) Version() string       { return a.version }
func (a *SandboxRegulatoryAdapter) SchemaVersion() string { return a.schemaVersion }

func (a *SandboxRegulatoryAdapter) FormatAndSubmit(_ context.Context, sar SuspiciousActivityReport) (RegulatorySubmissionResult, error) {
	envelope := map[string]any{
		"schemaVersion":      a.schemaVersion,
		"adapterVersion":     a.version,
		"reportNumber":       sar.ReportNumber,
		"screeningCaseId":    sar.ScreeningCaseID,
		"subjectUserId":      sar.UserID,
		"suspiciousAmount":   sar.SuspiciousAmount,
		"currency":           sar.Currency,
		"narrative":          sar.Narrative,
		"evidenceReferences": sar.EvidenceReferences,
		"makerUserId":        sar.MakerUserID,
		"checkerUserId":      sar.CheckerUserID,
		"generatedAt":        time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return RegulatorySubmissionResult{}, err
	}
	sum := sha256.Sum256(raw)
	return RegulatorySubmissionResult{
		SubmissionReference: "SBX-FILING-" + strings.ToUpper(uuid.NewString()[:10]),
		PayloadSHA256:       hex.EncodeToString(sum[:]),
		SubmittedAt:         time.Now().UTC(),
	}, nil
}
