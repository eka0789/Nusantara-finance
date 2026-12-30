package payments

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// RetryWithBackoff retries transient provider errors using exponential backoff.
// Non-transient errors (e.g. ErrProviderRejected, ErrProviderTimeout) stop
// immediately so ambiguous timeouts never trigger blind duplicate payouts.
func RetryWithBackoff[T any](ctx context.Context, maxAttempts int, baseDelay time.Duration, fn func(context.Context) (T, error)) (T, int, error) {
	var zero T
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	if baseDelay <= 0 {
		baseDelay = 10 * time.Millisecond
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		res, err := fn(ctx)
		if err == nil {
			return res, attempt, nil
		}
		lastErr = err
		if !errors.Is(err, ErrProviderTransient) || attempt == maxAttempts {
			return res, attempt, err
		}
		delay := baseDelay << (attempt - 1)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, attempt, ctx.Err()
		case <-timer.C:
		}
	}
	return zero, maxAttempts, lastErr
}

// QRAdapter wraps a QRPaymentProvider with production-approval safety checks
// and exponential backoff retries.
type QRAdapter struct {
	provider    QRPaymentProvider
	maxAttempts int
	baseDelay   time.Duration
}

func NewQRAdapter(p QRPaymentProvider) *QRAdapter {
	return &QRAdapter{provider: p, maxAttempts: 3, baseDelay: 15 * time.Millisecond}
}

func (a *QRAdapter) CreateQR(ctx context.Context, req QRCreateRequest) (QRCreateResponse, int, error) {
	if err := ensureProviderAllowed(a.provider); err != nil {
		return QRCreateResponse{}, 0, err
	}
	return RetryWithBackoff(ctx, a.maxAttempts, a.baseDelay, func(ctx context.Context) (QRCreateResponse, error) {
		return a.provider.CreateQRPayment(ctx, req)
	})
}

// VirtualAccountAdapter wraps a VirtualAccountProvider.
type VirtualAccountAdapter struct {
	provider    VirtualAccountProvider
	maxAttempts int
	baseDelay   time.Duration
}

func NewVirtualAccountAdapter(p VirtualAccountProvider) *VirtualAccountAdapter {
	return &VirtualAccountAdapter{provider: p, maxAttempts: 3, baseDelay: 15 * time.Millisecond}
}

func (a *VirtualAccountAdapter) CreateVA(ctx context.Context, req VACreateRequest) (VACreateResponse, int, error) {
	if err := ensureProviderAllowed(a.provider); err != nil {
		return VACreateResponse{}, 0, err
	}
	return RetryWithBackoff(ctx, a.maxAttempts, a.baseDelay, func(ctx context.Context) (VACreateResponse, error) {
		return a.provider.CreateVirtualAccount(ctx, req)
	})
}

// DisbursementAdapter wraps a DisbursementProvider.
type DisbursementAdapter struct {
	provider    DisbursementProvider
	maxAttempts int
	baseDelay   time.Duration
}

func NewDisbursementAdapter(p DisbursementProvider) *DisbursementAdapter {
	return &DisbursementAdapter{provider: p, maxAttempts: 3, baseDelay: 15 * time.Millisecond}
}

func (a *DisbursementAdapter) Disburse(ctx context.Context, req DisbursementRequest) (DisbursementResponse, int, error) {
	if err := ensureProviderAllowed(a.provider); err != nil {
		return DisbursementResponse{}, 0, err
	}
	return RetryWithBackoff(ctx, a.maxAttempts, a.baseDelay, func(ctx context.Context) (DisbursementResponse, error) {
		return a.provider.CreateDisbursement(ctx, req)
	})
}

// BankTransferAdapter wraps a BankTransferProvider (bank transfers & bill payments).
type BankTransferAdapter struct {
	provider    BankTransferProvider
	maxAttempts int
	baseDelay   time.Duration
}

func NewBankTransferAdapter(p BankTransferProvider) *BankTransferAdapter {
	return &BankTransferAdapter{provider: p, maxAttempts: 3, baseDelay: 15 * time.Millisecond}
}

func (a *BankTransferAdapter) Execute(ctx context.Context, req BankTransferRequest) (BankTransferResponse, int, error) {
	if err := ensureProviderAllowed(a.provider); err != nil {
		return BankTransferResponse{}, 0, err
	}
	return RetryWithBackoff(ctx, a.maxAttempts, a.baseDelay, func(ctx context.Context) (BankTransferResponse, error) {
		return a.provider.ExecuteBankTransfer(ctx, req)
	})
}

func ensureProviderAllowed(p PaymentProvider) error {
	if p == nil {
		return ErrProviderNotFound
	}
	meta := p.Metadata()
	if !meta.IsSandbox && !meta.ProductionApproved {
		return fmt.Errorf("%w: %s", ErrProviderNotApproved, meta.Code)
	}
	return nil
}

// ProviderRegistry stores typed adapters indexed by provider code.
type ProviderRegistry struct {
	mu           sync.RWMutex
	base         map[string]PaymentProvider
	qr           map[string]*QRAdapter
	va           map[string]*VirtualAccountAdapter
	disbursement map[string]*DisbursementAdapter
	bankTransfer map[string]*BankTransferAdapter
}

func NewProviderRegistry() *ProviderRegistry {
	return &ProviderRegistry{
		base:         make(map[string]PaymentProvider),
		qr:           make(map[string]*QRAdapter),
		va:           make(map[string]*VirtualAccountAdapter),
		disbursement: make(map[string]*DisbursementAdapter),
		bankTransfer: make(map[string]*BankTransferAdapter),
	}
}

// Register registers a provider and automatically wraps every capability interface it implements.
func (r *ProviderRegistry) Register(p PaymentProvider) error {
	if p == nil {
		return ErrInvalidInput
	}
	meta := p.Metadata()
	if !meta.IsSandbox && !meta.ProductionApproved {
		return fmt.Errorf("%w: %s", ErrProviderNotApproved, meta.Code)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.base[meta.Code] = p
	if qp, ok := p.(QRPaymentProvider); ok {
		r.qr[meta.Code] = NewQRAdapter(qp)
	}
	if vp, ok := p.(VirtualAccountProvider); ok {
		r.va[meta.Code] = NewVirtualAccountAdapter(vp)
	}
	if dp, ok := p.(DisbursementProvider); ok {
		r.disbursement[meta.Code] = NewDisbursementAdapter(dp)
	}
	if bp, ok := p.(BankTransferProvider); ok {
		r.bankTransfer[meta.Code] = NewBankTransferAdapter(bp)
	}
	return nil
}

func (r *ProviderRegistry) Base(code string) (PaymentProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.base[code]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProviderNotFound, code)
	}
	return p, nil
}

func (r *ProviderRegistry) QR(code string) (*QRAdapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.qr[code]
	if !ok {
		return nil, fmt.Errorf("%w: qr %s", ErrProviderNotFound, code)
	}
	return a, nil
}

func (r *ProviderRegistry) VirtualAccount(code string) (*VirtualAccountAdapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.va[code]
	if !ok {
		return nil, fmt.Errorf("%w: va %s", ErrProviderNotFound, code)
	}
	return a, nil
}

func (r *ProviderRegistry) Disbursement(code string) (*DisbursementAdapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.disbursement[code]
	if !ok {
		return nil, fmt.Errorf("%w: disbursement %s", ErrProviderNotFound, code)
	}
	return a, nil
}

func (r *ProviderRegistry) BankTransfer(code string) (*BankTransferAdapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.bankTransfer[code]
	if !ok {
		return nil, fmt.Errorf("%w: bank_transfer %s", ErrProviderNotFound, code)
	}
	return a, nil
}
