package txengine

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nusantara-finance/nusantara-finance/internal/identity"
)

type Principal = identity.Principal

// Authorizer checks RBAC permissions using the identity module.
type Authorizer interface {
	HasPermission(ctx context.Context, p Principal, permission, resourceID, ownerID, tenantID string) (bool, error)
}

var (
	ErrForbidden            = errors.New("forbidden")
	ErrNotFound             = errors.New("transaction resource not found")
	ErrInvalidInput         = errors.New("invalid transaction input")
	ErrInvalidTransition    = errors.New("invalid transaction state transition")
	ErrInsufficientFunds    = errors.New("insufficient available balance")
	ErrAccountFrozen        = errors.New("account or wallet is frozen")
	ErrAccountClosed        = errors.New("account or wallet is closed")
	ErrLimitExceeded        = errors.New("transaction limit exceeded")
	ErrIdempotencyConflict  = errors.New("idempotency key reused with different payload")
	ErrAlreadyReversed      = errors.New("transaction has already been reversed")
	ErrCurrencyMismatch     = errors.New("currency mismatch")
	ErrMakerCheckerConflict = errors.New("authorizer must be distinct from transaction initiator")
)

type FeeSchedule struct {
	ID              string    `json:"id"`
	TransactionType string    `json:"transactionType"`
	Currency        string    `json:"currency"`
	FeeMode         string    `json:"feeMode"`
	FixedFee        int64     `json:"fixedFee"`
	BPS             int32     `json:"bps"`
	MinFee          int64     `json:"minFee"`
	MaxFee          int64     `json:"maxFee"`
	Active          bool      `json:"active"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type StateTransition struct {
	ID            int64           `json:"id"`
	TransactionID string          `json:"transactionId"`
	FromStatus    string          `json:"fromStatus,omitempty"`
	ToStatus      string          `json:"toStatus"`
	ActorUserID   string          `json:"actorUserId,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
	CreatedAt     time.Time       `json:"createdAt"`
}

type Transaction struct {
	ID                   string            `json:"id"`
	Reference            string            `json:"reference"`
	IdempotencyKey       string            `json:"idempotencyKey"`
	TransactionType      string            `json:"transactionType"`
	Status               string            `json:"status"`
	SourceAccountID      string            `json:"sourceAccountId"`
	DestinationAccountID string            `json:"destinationAccountId"`
	SourceWalletID       string            `json:"sourceWalletId"`
	DestinationWalletID  string            `json:"destinationWalletId"`
	Amount               int64             `json:"amount"`
	FeeAmount            int64             `json:"feeAmount"`
	TotalDebitAmount     int64             `json:"totalDebitAmount"`
	Currency             string            `json:"currency"`
	JournalID            string            `json:"journalId,omitempty"`
	ReversalJournalID    string            `json:"reversalJournalId,omitempty"`
	Description          string            `json:"description,omitempty"`
	FailureCode          string            `json:"failureCode,omitempty"`
	FailureReason        string            `json:"failureReason,omitempty"`
	InitiatedBy          string            `json:"initiatedBy,omitempty"`
	AuthorizedBy         string            `json:"authorizedBy,omitempty"`
	TenantID             string            `json:"tenantId,omitempty"`
	Version              int64             `json:"version"`
	CreatedAt            time.Time         `json:"createdAt"`
	UpdatedAt            time.Time         `json:"updatedAt"`
	CompletedAt          *time.Time        `json:"completedAt,omitempty"`
	StateHistory         []StateTransition `json:"stateHistory,omitempty"`
}

type CreateTransferRequest struct {
	TransactionType      string         `json:"transactionType" validate:"omitempty,oneof=INTERNAL_TRANSFER INSTANT_FEE_TRANSFER MERCHANT_TRANSFER"`
	SourceWalletID       string         `json:"sourceWalletId" validate:"required,uuid4"`
	DestinationWalletID  string         `json:"destinationWalletId" validate:"required,uuid4"`
	Amount               int64          `json:"amount" validate:"required,gt=0"`
	Description          string         `json:"description" validate:"omitempty,max=500"`
	IdempotencyKey       string         `json:"idempotencyKey" validate:"omitempty,max=200"`
	RequireAuthorization bool           `json:"requireAuthorization"`
	Metadata             map[string]any `json:"metadata,omitempty"`
}

type HistoryFilter struct {
	Status   string
	Type     string
	WalletID string
	From     *time.Time
	To       *time.Time
	Limit    int
	Offset   int
}

type TransactionStatementItem struct {
	TransactionID   string    `json:"transactionId"`
	Reference       string    `json:"reference"`
	TransactionType string    `json:"transactionType"`
	Status          string    `json:"status"`
	Direction       string    `json:"direction"` // DEBIT or CREDIT from wallet's perspective
	CounterpartyID  string    `json:"counterpartyWalletId"`
	Amount          int64     `json:"amount"`
	FeeAmount       int64     `json:"feeAmount"`
	NetImpact       int64     `json:"netImpact"`
	JournalID       string    `json:"journalId,omitempty"`
	Description     string    `json:"description,omitempty"`
	EffectiveAt     time.Time `json:"effectiveAt"`
}

type TransactionStatement struct {
	WalletID       string                     `json:"walletId"`
	AccountID      string                     `json:"accountId"`
	Currency       string                     `json:"currency"`
	From           time.Time                  `json:"from"`
	To             time.Time                  `json:"to"`
	OpeningBalance int64                      `json:"openingBalance"`
	TotalDebits    int64                      `json:"totalDebits"`
	TotalCredits   int64                      `json:"totalCredits"`
	TotalFees      int64                      `json:"totalFees"`
	ClosingBalance int64                      `json:"closingBalance"`
	Items          []TransactionStatementItem `json:"items"`
	GeneratedAt    time.Time                  `json:"generatedAt"`
}

type OutboxEvent struct {
	ID            int64           `json:"id"`
	EventID       string          `json:"eventId"`
	AggregateType string          `json:"aggregateType"`
	AggregateID   string          `json:"aggregateId"`
	EventType     string          `json:"eventType"`
	Payload       json.RawMessage `json:"payload"`
	Headers       json.RawMessage `json:"headers"`
	Status        string          `json:"status"`
	Attempts      int             `json:"attempts"`
	CreatedAt     time.Time       `json:"createdAt"`
}

// EventSink delivers transactional outbox events to a broker or downstream consumer.
type EventSink interface {
	Publish(ctx context.Context, evt OutboxEvent) error
}
