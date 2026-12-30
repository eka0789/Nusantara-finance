package payments

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const SandboxProviderCode = "SANDBOX_MOCK"

// SandboxProvider is a deterministic, in-memory sandbox mock implementing all
// five partner payment interfaces for local development and integration testing.
// It contains zero real bank, BI-FAST, QRIS, or payment gateway credentials.
type SandboxProvider struct {
	webhookSecret string

	mu                sync.Mutex
	records           map[string]ProviderStatusResult
	transientFailures map[string]int // key -> remaining transient failures before success
}

func NewSandboxProvider(webhookSecret string) *SandboxProvider {
	if strings.TrimSpace(webhookSecret) == "" {
		webhookSecret = "sandbox-local-only-webhook-secret-do-not-use-in-prod"
	}
	return &SandboxProvider{
		webhookSecret:     webhookSecret,
		records:           make(map[string]ProviderStatusResult),
		transientFailures: make(map[string]int),
	}
}

func (s *SandboxProvider) Metadata() ProviderMetadata {
	return ProviderMetadata{
		Code:               SandboxProviderCode,
		Name:               "Nusantara Sandbox Payment Provider",
		IsSandbox:          true,
		ProductionApproved: false,
	}
}

func (s *SandboxProvider) WebhookSecret() string { return s.webhookSecret }

// SetTransientFailures configures the sandbox to return ErrProviderTransient
// for the first N calls matching key (orderReference) so retry backoff can be tested.
func (s *SandboxProvider) SetTransientFailures(orderRef string, count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transientFailures[orderRef] = count
}

// SetStatus overrides a provider reference's status in the sandbox store (used
// by tests to simulate asynchronous settlement or reconciliation outcomes).
func (s *SandboxProvider) SetStatus(providerRef, status string, amount int64, currency string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[providerRef] = ProviderStatusResult{
		ProviderReference: providerRef,
		Status:            status,
		Amount:            amount,
		Currency:          currency,
		UpdatedAt:         time.Now().UTC(),
	}
}

func (s *SandboxProvider) consumeTransient(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rem := s.transientFailures[key]; rem > 0 {
		s.transientFailures[key] = rem - 1
		return ErrProviderTransient
	}
	return nil
}

func (s *SandboxProvider) QueryStatus(_ context.Context, providerReference string) (ProviderStatusResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[providerReference]
	if !ok {
		return ProviderStatusResult{}, ErrNotFound
	}
	return rec, nil
}

func (s *SandboxProvider) Refund(_ context.Context, req RefundRequest) (RefundResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref := "SBX-REF-" + strings.ToUpper(uuid.NewString()[:10])
	if rec, ok := s.records[req.OriginalProviderReference]; ok {
		rec.Status = "REFUNDED"
		rec.UpdatedAt = time.Now().UTC()
		s.records[req.OriginalProviderReference] = rec
	}
	s.records[ref] = ProviderStatusResult{
		ProviderReference: ref,
		Status:            "COMPLETED",
		Amount:            req.Amount,
		Currency:          req.Currency,
		UpdatedAt:         time.Now().UTC(),
	}
	return RefundResponse{ProviderRefundReference: ref, Status: "COMPLETED"}, nil
}

func (s *SandboxProvider) CreateQRPayment(_ context.Context, req QRCreateRequest) (QRCreateResponse, error) {
	if err := s.consumeTransient(req.OrderReference); err != nil {
		return QRCreateResponse{}, err
	}
	ref := "SBX-QR-" + strings.ToUpper(uuid.NewString()[:10])
	payload := fmt.Sprintf("SANDBOX.QR.%s.%s.%d.%s", req.QRType, req.Currency, req.Amount, ref)
	s.SetStatus(ref, "PENDING", req.Amount, req.Currency)
	return QRCreateResponse{
		ProviderReference: ref,
		QRPayload:         payload,
		ExpiresAt:         req.ExpiresAt,
	}, nil
}

func (s *SandboxProvider) CreateVirtualAccount(_ context.Context, req VACreateRequest) (VACreateResponse, error) {
	if err := s.consumeTransient(req.OrderReference); err != nil {
		return VACreateResponse{}, err
	}
	ref := "SBX-VA-" + strings.ToUpper(uuid.NewString()[:10])
	vaNum := fmt.Sprintf("8899%012d", time.Now().UnixNano()%1_000_000_000_000)
	s.SetStatus(ref, "PENDING", req.ExpectedAmount, req.Currency)
	return VACreateResponse{
		ProviderReference: ref,
		VANumber:          vaNum,
		BankCode:          req.BankCode,
		ExpiresAt:         req.ExpiresAt,
	}, nil
}

func (s *SandboxProvider) CloseVirtualAccount(_ context.Context, providerReference string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.records[providerReference]; ok {
		rec.Status = "EXPIRED"
		rec.UpdatedAt = time.Now().UTC()
		s.records[providerReference] = rec
	}
	return nil
}

// CreateDisbursement supports deterministic sandbox triggers via AccountNumber:
// - ending in "0000" -> returns ErrProviderTimeout (leaves order in UNKNOWN state)
// - ending in "9999" -> returns FAILED immediately (triggers compensation workflow)
// - anything else    -> returns COMPLETED
func (s *SandboxProvider) CreateDisbursement(_ context.Context, req DisbursementRequest) (DisbursementResponse, error) {
	if err := s.consumeTransient(req.OrderReference); err != nil {
		return DisbursementResponse{}, err
	}
	ref := "SBX-DSB-" + strings.ToUpper(uuid.NewString()[:10])
	if strings.HasSuffix(req.AccountNumber, "0000") {
		// Ambiguous timeout: provider may have processed it asynchronously; status is UNKNOWN.
		s.SetStatus(ref, "COMPLETED", req.Amount, req.Currency)
		return DisbursementResponse{ProviderReference: ref, Status: "UNKNOWN"}, ErrProviderTimeout
	}
	if strings.HasSuffix(req.AccountNumber, "9999") {
		s.SetStatus(ref, "FAILED", req.Amount, req.Currency)
		return DisbursementResponse{
			ProviderReference: ref,
			Status:            "FAILED",
			FailureCode:       "SANDBOX_REJECTED",
			FailureReason:     "Sandbox destination account rejected payout",
		}, nil
	}
	s.SetStatus(ref, "COMPLETED", req.Amount, req.Currency)
	return DisbursementResponse{ProviderReference: ref, Status: "COMPLETED"}, nil
}

// ExecuteBankTransfer supports deterministic sandbox triggers via TargetNumber:
// - ending in "0000" -> ErrProviderTimeout (UNKNOWN)
// - ending in "9999" -> FAILED
// - anything else    -> COMPLETED
func (s *SandboxProvider) ExecuteBankTransfer(_ context.Context, req BankTransferRequest) (BankTransferResponse, error) {
	if err := s.consumeTransient(req.OrderReference); err != nil {
		return BankTransferResponse{}, err
	}
	ref := "SBX-BT-" + strings.ToUpper(uuid.NewString()[:10])
	if strings.HasSuffix(req.TargetNumber, "0000") {
		s.SetStatus(ref, "FAILED", req.Amount, req.Currency)
		return BankTransferResponse{ProviderReference: ref, Status: "UNKNOWN"}, ErrProviderTimeout
	}
	if strings.HasSuffix(req.TargetNumber, "9999") {
		s.SetStatus(ref, "FAILED", req.Amount, req.Currency)
		return BankTransferResponse{
			ProviderReference: ref,
			Status:            "FAILED",
			FailureCode:       "SANDBOX_BILL_REJECTED",
			FailureReason:     "Sandbox biller rejected payment",
		}, nil
	}
	s.SetStatus(ref, "COMPLETED", req.Amount, req.Currency)
	return BankTransferResponse{ProviderReference: ref, Status: "COMPLETED"}, nil
}
