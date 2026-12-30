// Package txengine implements Phase 5 — Transaction and Transfer Engine:
// explicit 9-state lifecycle, internal transfers with fees, transaction
// authorization, pending transaction handling, reversal workflows, statements,
// history, and transactional outbox publishing.
package txengine

import (
	"fmt"
	"math/bits"

	"github.com/nusantara-finance/nusantara-finance/internal/money"
)

// Explicit transaction lifecycle states.
const (
	StatusCreated    = "CREATED"
	StatusValidating = "VALIDATING"
	StatusPending    = "PENDING"
	StatusProcessing = "PROCESSING"
	StatusCompleted  = "COMPLETED"
	StatusFailed     = "FAILED"
	StatusCancelled  = "CANCELLED"
	StatusReversed   = "REVERSED"
	StatusUnknown    = "UNKNOWN"
)

// Supported transaction types.
const (
	TypeInternalTransfer   = "INTERNAL_TRANSFER"
	TypeInstantFeeTransfer = "INSTANT_FEE_TRANSFER"
	TypeMerchantTransfer   = "MERCHANT_TRANSFER"
)

// Fee calculation modes.
const (
	FeeModeFixed  = "FIXED"
	FeeModeBPS    = "BPS"
	FeeModeHybrid = "HYBRID"
)

// allowedTransitions mirrors transactions.prevent_invalid_transaction_transition()
// in PostgreSQL migration 000005.
var allowedTransitions = map[string]map[string]bool{
	StatusCreated: {
		StatusValidating: true,
		StatusCancelled:  true,
		StatusFailed:     true,
	},
	StatusValidating: {
		StatusPending:    true,
		StatusProcessing: true,
		StatusFailed:     true,
		StatusCancelled:  true,
	},
	StatusPending: {
		StatusProcessing: true,
		StatusCancelled:  true,
		StatusFailed:     true,
		StatusUnknown:    true,
	},
	StatusProcessing: {
		StatusCompleted: true,
		StatusFailed:    true,
		StatusUnknown:   true,
	},
	StatusUnknown: {
		StatusCompleted: true,
		StatusFailed:    true,
		StatusReversed:  true,
	},
	StatusCompleted: {
		StatusReversed: true,
	},
	StatusFailed:    {},
	StatusCancelled: {},
	StatusReversed:  {},
}

// CanTransition reports whether transitioning from -> to is permitted.
func CanTransition(from, to string) bool {
	next, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	return next[to]
}

// IsTerminal reports whether a transaction status allows no further transitions.
func IsTerminal(status string) bool {
	return status == StatusFailed || status == StatusCancelled || status == StatusReversed
}

// CalculateFee computes an exact integer minor-unit fee from a FeeSchedule
// without any floating-point arithmetic. Basis points (1 bps = 0.01%) round up
// to the nearest minor unit when fractional so fees are deterministic.
func CalculateFee(amount int64, s FeeSchedule) (int64, error) {
	if amount <= 0 {
		return 0, fmt.Errorf("%w: amount must be positive", ErrInvalidInput)
	}
	var bpsFee int64
	if s.FeeMode == FeeModeBPS || s.FeeMode == FeeModeHybrid {
		if s.BPS < 0 || s.BPS > 10000 {
			return 0, fmt.Errorf("%w: invalid bps %d", ErrInvalidInput, s.BPS)
		}
		if s.BPS > 0 {
			// Overflow-safe ceiling integer division: ceil(amount * bps / 10000) using 128-bit arithmetic.
			hi, lo := bits.Mul64(uint64(amount), uint64(s.BPS))
			lo, carry := bits.Add64(lo, 9999, 0)
			hi += carry
			if hi >= 10000 {
				return 0, money.ErrOverflow
			}
			raw, _ := bits.Div64(hi, lo, 10000)
			if raw > uint64(1<<62) {
				return 0, money.ErrOverflow
			}
			bpsFee = int64(raw)
		}
	}

	var total int64
	var err error
	switch s.FeeMode {
	case FeeModeFixed:
		total = s.FixedFee
	case FeeModeBPS:
		total = bpsFee
	case FeeModeHybrid:
		total, err = money.SafeAdd(s.FixedFee, bpsFee)
		if err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("%w: unsupported fee mode %q", ErrInvalidInput, s.FeeMode)
	}

	if s.MinFee > 0 && total < s.MinFee {
		total = s.MinFee
	}
	if s.MaxFee > 0 && total > s.MaxFee {
		total = s.MaxFee
	}
	return total, nil
}
