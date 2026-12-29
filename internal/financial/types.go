package financial

import (
	"encoding/json"
	"time"
)

// Domain constants matching PostgreSQL CHECK constraints.
const (
	AccountTypePersonal = "PERSONAL"
	AccountTypeBusiness = "BUSINESS"
	AccountTypeMerchant = "MERCHANT"
	AccountTypeTreasury = "TREASURY"

	AccountStatusActive         = "ACTIVE"
	AccountStatusFrozen         = "FROZEN"
	AccountStatusClosurePending = "CLOSURE_PENDING"
	AccountStatusClosed         = "CLOSED"

	WalletTypeMain               = "MAIN"
	WalletTypeSavings            = "SAVINGS"
	WalletTypeEscrow             = "ESCROW"
	WalletTypeMerchantSettlement = "MERCHANT_SETTLEMENT"
	WalletTypeFees               = "FEES"

	WalletStatusActive = "ACTIVE"
	WalletStatusFrozen = "FROZEN"
	WalletStatusClosed = "CLOSED"

	SideDebit  = "DEBIT"
	SideCredit = "CREDIT"

	JournalTypePosting    = "POSTING"
	JournalTypeTransfer   = "TRANSFER"
	JournalTypeFunding    = "FUNDING"
	JournalTypeWithdrawal = "WITHDRAWAL"
	JournalTypeFee        = "FEE"
	JournalTypeAdjustment = "ADJUSTMENT"
	JournalTypeReversal   = "REVERSAL"
)

type Account struct {
	ID            string         `json:"id"`
	AccountNumber string         `json:"accountNumber"`
	OwnerUserID   string         `json:"ownerUserId"`
	TenantID      string         `json:"tenantId,omitempty"`
	AccountType   string         `json:"accountType"`
	Currency      string         `json:"currency"`
	Status        string         `json:"status"`
	FreezeReason  string         `json:"freezeReason,omitempty"`
	ClosureReason string         `json:"closureReason,omitempty"`
	Version       int64          `json:"version"`
	Limits        *AccountLimits `json:"limits,omitempty"`
	Wallets       []Wallet       `json:"wallets,omitempty"`
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
}

type AccountLimits struct {
	AccountID         string    `json:"accountId"`
	Currency          string    `json:"currency"`
	SingleDebitLimit  int64     `json:"singleDebitLimit"`
	DailyDebitLimit   int64     `json:"dailyDebitLimit"`
	MonthlyDebitLimit int64     `json:"monthlyDebitLimit"`
	DailyCreditLimit  int64     `json:"dailyCreditLimit"`
	MaxBalanceLimit   int64     `json:"maxBalanceLimit"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

type AccountHolder struct {
	ID        string    `json:"id"`
	AccountID string    `json:"accountId"`
	UserID    string    `json:"userId"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}

type Wallet struct {
	ID               string    `json:"id"`
	WalletNumber     string    `json:"walletNumber"`
	AccountID        string    `json:"accountId"`
	OwnerUserID      string    `json:"ownerUserId"`
	TenantID         string    `json:"tenantId,omitempty"`
	LedgerAccountID  string    `json:"ledgerAccountId"`
	WalletType       string    `json:"walletType"`
	Currency         string    `json:"currency"`
	Status           string    `json:"status"`
	AvailableBalance int64     `json:"availableBalance"`
	PostedBalance    int64     `json:"postedBalance"`
	BalanceVersion   int64     `json:"balanceVersion"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type WalletBalance struct {
	WalletID             string    `json:"walletId"`
	LedgerAccountID      string    `json:"ledgerAccountId"`
	Currency             string    `json:"currency"`
	AvailableBalance     int64     `json:"availableBalance"`
	PostedBalance        int64     `json:"postedBalance"`
	LedgerDerivedBalance int64     `json:"ledgerDerivedBalance"`
	Reconciled           bool      `json:"reconciled"`
	Version              int64     `json:"version"`
	LastJournalID        string    `json:"lastJournalId,omitempty"`
	UpdatedAt            time.Time `json:"updatedAt"`
}

type ChartOfAccount struct {
	ID            string    `json:"id"`
	Code          string    `json:"code"`
	Name          string    `json:"name"`
	Category      string    `json:"category"`
	NormalBalance string    `json:"normalBalance"`
	ParentCode    string    `json:"parentCode,omitempty"`
	IsSystem      bool      `json:"isSystem"`
	AllowNegative bool      `json:"allowNegative"`
	Active        bool      `json:"active"`
	CreatedAt     time.Time `json:"createdAt"`
}

type LedgerAccount struct {
	ID               string    `json:"id"`
	Code             string    `json:"code"`
	ChartAccountCode string    `json:"chartAccountCode"`
	Name             string    `json:"name"`
	Currency         string    `json:"currency"`
	NormalBalance    string    `json:"normalBalance"`
	OwnerUserID      string    `json:"ownerUserId,omitempty"`
	TenantID         string    `json:"tenantId,omitempty"`
	IsSystem         bool      `json:"isSystem"`
	AllowNegative    bool      `json:"allowNegative"`
	Status           string    `json:"status"`
	PostedBalance    int64     `json:"postedBalance"`
	AvailableBalance int64     `json:"availableBalance"`
	Version          int64     `json:"version"`
	CreatedAt        time.Time `json:"createdAt"`
}

type JournalEntryInput struct {
	LedgerAccountID string `json:"ledgerAccountId" validate:"required,uuid4"`
	Side            string `json:"side" validate:"required,oneof=DEBIT CREDIT"`
	Amount          int64  `json:"amount" validate:"required,gt=0"`
	Description     string `json:"description,omitempty" validate:"omitempty,max=250"`
}

type PostJournalRequest struct {
	Reference         string              `json:"reference,omitempty" validate:"omitempty,min=4,max=80"`
	ExternalReference string              `json:"externalReference,omitempty" validate:"omitempty,max=120"`
	JournalType       string              `json:"journalType" validate:"required,oneof=POSTING TRANSFER FUNDING WITHDRAWAL FEE ADJUSTMENT REVERSAL"`
	Currency          string              `json:"currency" validate:"required,len=3"`
	Description       string              `json:"description" validate:"required,min=1,max=500"`
	IdempotencyKey    string              `json:"idempotencyKey,omitempty" validate:"omitempty,min=1,max=200"`
	Metadata          map[string]any      `json:"metadata,omitempty"`
	Entries           []JournalEntryInput `json:"entries" validate:"required,min=2,dive"`
}

type JournalEntry struct {
	ID              string    `json:"id"`
	JournalID       string    `json:"journalId"`
	EntryIndex      int16     `json:"entryIndex"`
	LedgerAccountID string    `json:"ledgerAccountId"`
	Side            string    `json:"side"`
	Amount          int64     `json:"amount"`
	Currency        string    `json:"currency"`
	BalanceAfter    int64     `json:"balanceAfter"`
	Description     string    `json:"description,omitempty"`
	PostedAt        time.Time `json:"postedAt"`
}

type JournalTransaction struct {
	ID                string          `json:"id"`
	Reference         string          `json:"reference"`
	ExternalReference string          `json:"externalReference,omitempty"`
	JournalType       string          `json:"journalType"`
	Currency          string          `json:"currency"`
	Status            string          `json:"status"`
	Description       string          `json:"description"`
	IdempotencyKey    string          `json:"idempotencyKey,omitempty"`
	ReversalOfID      string          `json:"reversalOfId,omitempty"`
	ReversedByID      string          `json:"reversedById,omitempty"`
	PostedBy          string          `json:"postedBy,omitempty"`
	EffectiveAt       time.Time       `json:"effectiveAt"`
	PostedAt          time.Time       `json:"postedAt"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	Entries           []JournalEntry  `json:"entries"`
}

type Transfer struct {
	ID                  string    `json:"id"`
	Reference           string    `json:"reference"`
	SourceWalletID      string    `json:"sourceWalletId"`
	DestinationWalletID string    `json:"destinationWalletId"`
	Amount              int64     `json:"amount"`
	Currency            string    `json:"currency"`
	JournalID           string    `json:"journalId"`
	IdempotencyKey      string    `json:"idempotencyKey"`
	Status              string    `json:"status"`
	Description         string    `json:"description,omitempty"`
	CreatedAt           time.Time `json:"createdAt"`
}

type StatementEntry struct {
	JournalID         string    `json:"journalId"`
	JournalReference  string    `json:"journalReference"`
	ExternalReference string    `json:"externalReference,omitempty"`
	JournalType       string    `json:"journalType"`
	WalletID          string    `json:"walletId"`
	LedgerAccountID   string    `json:"ledgerAccountId"`
	Side              string    `json:"side"`
	Amount            int64     `json:"amount"`
	SignedDelta       int64     `json:"signedDelta"`
	BalanceAfter      int64     `json:"balanceAfter"`
	Description       string    `json:"description"`
	PostedAt          time.Time `json:"postedAt"`
}

type AccountStatement struct {
	AccountID      string           `json:"accountId"`
	AccountNumber  string           `json:"accountNumber"`
	WalletID       string           `json:"walletId,omitempty"`
	Currency       string           `json:"currency"`
	From           time.Time        `json:"from"`
	To             time.Time        `json:"to"`
	OpeningBalance int64            `json:"openingBalance"`
	TotalDebits    int64            `json:"totalDebits"`
	TotalCredits   int64            `json:"totalCredits"`
	ClosingBalance int64            `json:"closingBalance"`
	Entries        []StatementEntry `json:"entries"`
	GeneratedAt    time.Time        `json:"generatedAt"`
}
