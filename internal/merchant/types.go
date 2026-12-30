// Package merchant implements Phase 7 — Merchant Operations, Maker-Checker
// Settlement reconciled against posted ledger entries, and Automated Provider
// Statement Reconciliation with exception management.
package merchant

import (
	"context"
	"errors"
	"time"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
)

type Principal = identity.Principal

type Authorizer interface {
	HasPermission(ctx context.Context, p Principal, permission, resourceID, ownerID, tenantID string) (bool, error)
}

var (
	ErrForbidden                  = errors.New("forbidden")
	ErrNotFound                   = errors.New("merchant resource not found")
	ErrInvalidInput               = errors.New("invalid merchant input")
	ErrConflict                   = errors.New("merchant state conflict")
	ErrMerchantNotVerified        = errors.New("merchant business verification is required")
	ErrMakerCheckerConflict       = errors.New("checker must be distinct from maker")
	ErrInsufficientFunds          = errors.New("insufficient settlement wallet balance")
	ErrLedgerReconciliationFailed = errors.New("settlement batch failed ledger reconciliation")
	ErrIdempotencyConflict        = errors.New("idempotency key reused with different payload")
	ErrInvalidCredential          = errors.New("invalid or revoked merchant API credential")
)

type Merchant struct {
	ID                 string     `json:"id"`
	MerchantCode       string     `json:"merchantCode"`
	TenantID           string     `json:"tenantId"`
	OwnerUserID        string     `json:"ownerUserId"`
	BusinessName       string     `json:"businessName"`
	BusinessType       string     `json:"businessType"`
	TaxIDMasked        string     `json:"taxIdMasked"`
	AccountID          string     `json:"accountId"`
	CollectionWalletID string     `json:"collectionWalletId"`
	SettlementWalletID string     `json:"settlementWalletId"`
	Currency           string     `json:"currency"`
	FeeBPS             int32      `json:"feeBps"`
	VerificationStatus string     `json:"verificationStatus"`
	VerificationReason string     `json:"verificationReason,omitempty"`
	Status             string     `json:"status"`
	VerifiedAt         *time.Time `json:"verifiedAt,omitempty"`
	CreatedAt          time.Time  `json:"createdAt"`
}

type MerchantUser struct {
	ID         string    `json:"id"`
	MerchantID string    `json:"merchantId"`
	UserID     string    `json:"userId"`
	Role       string    `json:"role"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"createdAt"`
}

type APICredential struct {
	ID          string     `json:"id"`
	MerchantID  string     `json:"merchantId"`
	Label       string     `json:"label"`
	KeyID       string     `json:"keyId"`
	PlainSecret string     `json:"secret,omitempty"` // Returned ONLY once upon creation; never persisted.
	Scopes      []string   `json:"scopes"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"createdAt"`
	RevokedAt   *time.Time `json:"revokedAt,omitempty"`
}

type MerchantTransaction struct {
	ID                string     `json:"id"`
	Reference         string     `json:"reference"`
	IdempotencyKey    string     `json:"idempotencyKey"`
	MerchantID        string     `json:"merchantId"`
	ProviderCode      string     `json:"providerCode"`
	ProviderReference string     `json:"providerReference"`
	GrossAmount       int64      `json:"grossAmount"`
	FeeAmount         int64      `json:"feeAmount"`
	NetAmount         int64      `json:"netAmount"`
	Currency          string     `json:"currency"`
	Status            string     `json:"status"`
	JournalID         string     `json:"journalId"`
	Description       string     `json:"description,omitempty"`
	CollectedAt       time.Time  `json:"collectedAt"`
	SettledAt         *time.Time `json:"settledAt,omitempty"`
}

type MerchantDashboard struct {
	MerchantID              string    `json:"merchantId"`
	Currency                string    `json:"currency"`
	CollectionWalletBalance int64     `json:"collectionWalletBalance"`
	SettlementWalletBalance int64     `json:"settlementWalletBalance"`
	TotalTransactions       int       `json:"totalTransactions"`
	TotalGrossVolume        int64     `json:"totalGrossVolume"`
	TotalFees               int64     `json:"totalFees"`
	TotalNetVolume          int64     `json:"totalNetVolume"`
	UnsettledCount          int       `json:"unsettledCount"`
	UnsettledNetAmount      int64     `json:"unsettledNetAmount"`
	SettledCount            int       `json:"settledCount"`
	SettledNetAmount        int64     `json:"settledNetAmount"`
	GeneratedAt             time.Time `json:"generatedAt"`
}

type SettlementSchedule struct {
	MerchantID         string    `json:"merchantId"`
	Cadence            string    `json:"cadence"`
	SettlementFeeFixed int64     `json:"settlementFeeFixed"`
	SettlementFeeBPS   int32     `json:"settlementFeeBps"`
	MinPayoutAmount    int64     `json:"minPayoutAmount"`
	Active             bool      `json:"active"`
	NextRunAt          time.Time `json:"nextRunAt"`
}

type MerchantSettlementBatch struct {
	ID              string     `json:"id"`
	Reference       string     `json:"reference"`
	MerchantID      string     `json:"merchantId"`
	Currency        string     `json:"currency"`
	ItemCount       int        `json:"itemCount"`
	GrossAmount     int64      `json:"grossAmount"`
	FeeAmount       int64      `json:"feeAmount"`
	NetAmount       int64      `json:"netAmount"`
	Status          string     `json:"status"`
	MakerUserID     string     `json:"makerUserId"`
	CheckerUserID   string     `json:"checkerUserId,omitempty"`
	JournalID       string     `json:"journalId,omitempty"`
	RejectionReason string     `json:"rejectionReason,omitempty"`
	ApprovedAt      *time.Time `json:"approvedAt,omitempty"`
	ExecutedAt      *time.Time `json:"executedAt,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
}

type ProviderStatementLineInput struct {
	ProviderReference string    `json:"providerReference" validate:"required,min=2,max=120"`
	Amount            int64     `json:"amount" validate:"required,gt=0"`
	Currency          string    `json:"currency" validate:"required,len=3"`
	ProviderStatus    string    `json:"providerStatus" validate:"required,min=2,max=40"`
	SettledAt         time.Time `json:"settledAt" validate:"required"`
}

type ImportStatementRequest struct {
	ProviderCode       string                       `json:"providerCode" validate:"required,min=2,max=40"`
	StatementReference string                       `json:"statementReference" validate:"required,min=4,max=80"`
	Currency           string                       `json:"currency" validate:"required,len=3"`
	PeriodStart        time.Time                    `json:"periodStart" validate:"required"`
	PeriodEnd          time.Time                    `json:"periodEnd" validate:"required"`
	DelayThresholdSec  int64                        `json:"delayThresholdSeconds,omitempty"` // default 86400 (24h)
	Lines              []ProviderStatementLineInput `json:"lines" validate:"required,dive"`
}

type ReconciliationException struct {
	ID                    string     `json:"id"`
	ReportID              string     `json:"reportId"`
	ProviderReference     string     `json:"providerReference"`
	MerchantTransactionID string     `json:"merchantTransactionId,omitempty"`
	ExceptionType         string     `json:"exceptionType"`
	ExpectedAmount        int64      `json:"expectedAmount"`
	ActualAmount          int64      `json:"actualAmount"`
	Currency              string     `json:"currency"`
	Status                string     `json:"status"`
	Details               string     `json:"details,omitempty"`
	ResolutionNotes       string     `json:"resolutionNotes,omitempty"`
	ResolvedBy            string     `json:"resolvedBy,omitempty"`
	CreatedAt             time.Time  `json:"createdAt"`
	ResolvedAt            *time.Time `json:"resolvedAt,omitempty"`
}

type StatementReconciliationReport struct {
	ID                      string                    `json:"id"`
	StatementID             string                    `json:"statementId"`
	ProviderCode            string                    `json:"providerCode"`
	Currency                string                    `json:"currency"`
	TotalLines              int                       `json:"totalLines"`
	MatchedCount            int                       `json:"matchedCount"`
	DuplicateCount          int                       `json:"duplicateCount"`
	MissingInternalCount    int                       `json:"missingInternalCount"`
	MissingProviderCount    int                       `json:"missingProviderCount"`
	DelayedCount            int                       `json:"delayedCount"`
	AmountMismatchCount     int                       `json:"amountMismatchCount"`
	SettlementMismatchCount int                       `json:"settlementMismatchCount"`
	Status                  string                    `json:"status"`
	Exceptions              []ReconciliationException `json:"exceptions"`
	CreatedAt               time.Time                 `json:"createdAt"`
}
