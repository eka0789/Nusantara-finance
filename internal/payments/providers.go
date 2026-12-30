// Package payments implements Phase 6 — Payment and Partner Integration with a
// provider-independent architecture, sandbox mock providers, signed webhooks,
// replay protection, exponential backoff retry, DLQ, settlement, refunds,
// compensation, and provider reconciliation.
package payments

import (
	"context"
	"errors"
	"time"
)

// Provider-independent errors.
var (
	ErrProviderNotFound        = errors.New("payment provider not registered")
	ErrProviderNotApproved     = errors.New("real-money production provider is not approved")
	ErrProviderTimeout         = errors.New("payment provider request timed out (outcome unknown)")
	ErrProviderTransient       = errors.New("payment provider transient error")
	ErrProviderRejected        = errors.New("payment provider rejected request")
	ErrInvalidWebhookSignature = errors.New("invalid webhook signature")
	ErrStaleWebhookTimestamp   = errors.New("webhook timestamp outside allowed tolerance")
	ErrReplayDetected          = errors.New("duplicate webhook event replay detected")
	ErrForbidden               = errors.New("forbidden")
	ErrNotFound                = errors.New("payment resource not found")
	ErrInvalidInput            = errors.New("invalid payment input")
	ErrConflict                = errors.New("payment state conflict")
	ErrInsufficientFunds       = errors.New("insufficient available balance")
	ErrIdempotencyConflict     = errors.New("idempotency key reused with different payload")
)

// ProviderMetadata describes a registered payment partner integration.
type ProviderMetadata struct {
	Code               string
	Name               string
	IsSandbox          bool
	ProductionApproved bool
}

// ProviderStatusResult is the normalized provider-side status returned on inquiry
// or reconciliation.
type ProviderStatusResult struct {
	ProviderReference string
	Status            string // PENDING, PROCESSING, COMPLETED, FAILED, EXPIRED, REFUNDED, UNKNOWN
	Amount            int64
	Currency          string
	FailureCode       string
	FailureReason     string
	UpdatedAt         time.Time
}

type RefundRequest struct {
	OriginalProviderReference string
	RefundReference           string
	Amount                    int64
	Currency                  string
	Reason                    string
}

type RefundResponse struct {
	ProviderRefundReference string
	Status                  string // COMPLETED, PENDING, FAILED
}

// PaymentProvider is the base interface every partner integration implements.
type PaymentProvider interface {
	Metadata() ProviderMetadata
	WebhookSecret() string
	QueryStatus(ctx context.Context, providerReference string) (ProviderStatusResult, error)
	Refund(ctx context.Context, req RefundRequest) (RefundResponse, error)
}

type QRCreateRequest struct {
	OrderReference string
	QRType         string // DYNAMIC, STATIC
	MerchantLabel  string
	Amount         int64
	Currency       string
	ExpiresAt      time.Time
}

type QRCreateResponse struct {
	ProviderReference string
	QRPayload         string
	ExpiresAt         time.Time
}

// QRPaymentProvider abstracts QR payment generation and inquiry (sandbox or approved partner).
type QRPaymentProvider interface {
	PaymentProvider
	CreateQRPayment(ctx context.Context, req QRCreateRequest) (QRCreateResponse, error)
}

type VACreateRequest struct {
	OrderReference string
	BankCode       string
	CustomerName   string
	ExpectedAmount int64
	Currency       string
	ExpiresAt      time.Time
}

type VACreateResponse struct {
	ProviderReference string
	VANumber          string
	BankCode          string
	ExpiresAt         time.Time
}

// VirtualAccountProvider abstracts virtual account issuance and lifecycle.
type VirtualAccountProvider interface {
	PaymentProvider
	CreateVirtualAccount(ctx context.Context, req VACreateRequest) (VACreateResponse, error)
	CloseVirtualAccount(ctx context.Context, providerReference string) error
}

type DisbursementRequest struct {
	OrderReference string
	IdempotencyKey string
	BankCode       string
	AccountNumber  string
	AccountName    string
	Amount         int64
	Currency       string
	Description    string
}

type DisbursementResponse struct {
	ProviderReference string
	Status            string // PROCESSING, COMPLETED, FAILED, UNKNOWN
	FailureCode       string
	FailureReason     string
}

// DisbursementProvider abstracts outbound payout/disbursement rails.
type DisbursementProvider interface {
	PaymentProvider
	CreateDisbursement(ctx context.Context, req DisbursementRequest) (DisbursementResponse, error)
}

type BankTransferRequest struct {
	OrderReference string
	IdempotencyKey string
	Direction      string // INBOUND, OUTBOUND
	BillerOrBank   string
	TargetNumber   string
	Amount         int64
	Currency       string
	Description    string
}

type BankTransferResponse struct {
	ProviderReference string
	Status            string // PENDING, PROCESSING, COMPLETED, FAILED, UNKNOWN
	FailureCode       string
	FailureReason     string
}

// BankTransferProvider abstracts bank transfer and bill payment partner rails.
type BankTransferProvider interface {
	PaymentProvider
	ExecuteBankTransfer(ctx context.Context, req BankTransferRequest) (BankTransferResponse, error)
}
