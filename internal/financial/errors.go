package financial

import "errors"

var (
	ErrForbidden           = errors.New("forbidden")
	ErrNotFound            = errors.New("financial resource not found")
	ErrInvalidInput        = errors.New("invalid financial input")
	ErrConflict            = errors.New("financial state conflict")
	ErrUnbalancedJournal   = errors.New("journal entries are not balanced")
	ErrInsufficientFunds   = errors.New("insufficient available balance")
	ErrAccountFrozen       = errors.New("account or wallet is frozen")
	ErrAccountClosed       = errors.New("account or wallet is closed")
	ErrLimitExceeded       = errors.New("account limit exceeded")
	ErrIdempotencyConflict = errors.New("idempotency key reused with different payload")
	ErrAlreadyReversed     = errors.New("journal has already been reversed")
	ErrNonZeroBalance      = errors.New("account cannot be closed while any wallet has a non-zero balance")
	ErrCurrencyMismatch    = errors.New("currency mismatch")
)
