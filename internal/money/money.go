// Package money implements exact integer minor-unit monetary values with
// currency-specific precision. Floating-point types are never used.
package money

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

var (
	ErrUnsupportedCurrency = errors.New("unsupported currency")
	ErrCurrencyMismatch    = errors.New("currency mismatch")
	ErrNonPositiveAmount   = errors.New("amount must be positive")
	ErrOverflow            = errors.New("monetary integer overflow")
	ErrInvalidFormat       = errors.New("invalid monetary string format")
)

// CurrencySpec defines an ISO 4217 currency and its minor-unit decimal precision.
type CurrencySpec struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Precision uint8  `json:"precision"`
}

// supportedCurrencies mirrors the seeded ledger.currencies catalog.
var supportedCurrencies = map[string]CurrencySpec{
	"IDR": {Code: "IDR", Name: "Indonesian Rupiah", Precision: 0},
	"USD": {Code: "USD", Name: "US Dollar", Precision: 2},
	"SGD": {Code: "SGD", Name: "Singapore Dollar", Precision: 2},
	"EUR": {Code: "EUR", Name: "Euro", Precision: 2},
	"JPY": {Code: "JPY", Name: "Japanese Yen", Precision: 0},
	"MYR": {Code: "MYR", Name: "Malaysian Ringgit", Precision: 2},
	"BHD": {Code: "BHD", Name: "Bahraini Dinar", Precision: 3},
}

// LookupCurrency validates and normalizes an ISO 4217 currency code.
func LookupCurrency(code string) (CurrencySpec, error) {
	normalized := strings.ToUpper(strings.TrimSpace(code))
	spec, ok := supportedCurrencies[normalized]
	if !ok {
		return CurrencySpec{}, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, code)
	}
	return spec, nil
}

// SupportedCurrencies returns a copy of all registered currency specifications.
func SupportedCurrencies() []CurrencySpec {
	out := make([]CurrencySpec, 0, len(supportedCurrencies))
	for _, code := range []string{"IDR", "USD", "SGD", "EUR", "JPY", "MYR", "BHD"} {
		out = append(out, supportedCurrencies[code])
	}
	return out
}

// Money represents an exact monetary value in integer minor units.
// For IDR (precision 0), Amount=10000 means Rp 10,000.
// For USD (precision 2), Amount=10050 means $100.50.
// For BHD (precision 3), Amount=100500 means 100.500 BHD.
type Money struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// New validates currency and constructs a Money value.
func New(amount int64, currency string) (Money, error) {
	spec, err := LookupCurrency(currency)
	if err != nil {
		return Money{}, err
	}
	return Money{Amount: amount, Currency: spec.Code}, nil
}

// Positive constructs a Money value that must be strictly greater than zero.
func Positive(amount int64, currency string) (Money, error) {
	if amount <= 0 {
		return Money{}, ErrNonPositiveAmount
	}
	return New(amount, currency)
}

// Add returns m + other with currency matching and int64 overflow protection.
func (m Money) Add(other Money) (Money, error) {
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: %s vs %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	sum, err := SafeAdd(m.Amount, other.Amount)
	if err != nil {
		return Money{}, err
	}
	return Money{Amount: sum, Currency: m.Currency}, nil
}

// Sub returns m - other with currency matching and int64 overflow protection.
func (m Money) Sub(other Money) (Money, error) {
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: %s vs %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	diff, err := SafeSub(m.Amount, other.Amount)
	if err != nil {
		return Money{}, err
	}
	return Money{Amount: diff, Currency: m.Currency}, nil
}

// FormatMajor renders the minor-unit amount as an exact decimal string using
// the currency's precision without converting through float64.
func (m Money) FormatMajor() (string, error) {
	spec, err := LookupCurrency(m.Currency)
	if err != nil {
		return "", err
	}
	if spec.Precision == 0 {
		return strconv.FormatInt(m.Amount, 10), nil
	}
	scale := pow10(spec.Precision)
	neg := m.Amount < 0
	var abs uint64
	if neg {
		abs = uint64(-(m.Amount + 1)) + 1
	} else {
		abs = uint64(m.Amount)
	}
	major := abs / scale
	minor := abs % scale
	prefix := ""
	if neg {
		prefix = "-"
	}
	return fmt.Sprintf("%s%d.%0*d", prefix, major, spec.Precision, minor), nil
}

// ParseMajor parses an exact decimal string (e.g. "125.50" for USD, "50000" for IDR)
// into integer minor units using the currency's precision. Rejects excess decimals
// rather than rounding silently.
func ParseMajor(raw string, currency string) (Money, error) {
	spec, err := LookupCurrency(currency)
	if err != nil {
		return Money{}, err
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return Money{}, ErrInvalidFormat
	}
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return Money{}, ErrInvalidFormat
	}

	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return Money{}, ErrInvalidFormat
	}
	majorStr := parts[0]
	minorStr := ""
	if len(parts) == 2 {
		minorStr = parts[1]
	}
	if majorStr == "" || !allDigits(majorStr) || !allDigits(minorStr) {
		return Money{}, ErrInvalidFormat
	}
	if len(minorStr) > int(spec.Precision) {
		return Money{}, fmt.Errorf("%w: %s allows at most %d decimal places", ErrInvalidFormat, spec.Code, spec.Precision)
	}

	majorVal, err := strconv.ParseUint(majorStr, 10, 64)
	if err != nil {
		return Money{}, ErrOverflow
	}
	scale := pow10(spec.Precision)
	if majorVal > math.MaxUint64/scale {
		return Money{}, ErrOverflow
	}
	total := majorVal * scale

	if spec.Precision > 0 {
		padded := minorStr + strings.Repeat("0", int(spec.Precision)-len(minorStr))
		minorVal, err := strconv.ParseUint(padded, 10, 64)
		if err != nil {
			return Money{}, ErrOverflow
		}
		if total > math.MaxUint64-minorVal {
			return Money{}, ErrOverflow
		}
		total += minorVal
	}

	if neg {
		if total > uint64(math.MaxInt64)+1 {
			return Money{}, ErrOverflow
		}
		if total == uint64(math.MaxInt64)+1 {
			return Money{Amount: math.MinInt64, Currency: spec.Code}, nil
		}
		return Money{Amount: -int64(total), Currency: spec.Code}, nil
	}
	if total > uint64(math.MaxInt64) {
		return Money{}, ErrOverflow
	}
	return Money{Amount: int64(total), Currency: spec.Code}, nil
}

// SafeAdd adds two int64 values and returns ErrOverflow on overflow.
func SafeAdd(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, ErrOverflow
	}
	return a + b, nil
}

// SafeSub subtracts b from a and returns ErrOverflow on overflow.
func SafeSub(a, b int64) (int64, error) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, ErrOverflow
	}
	return a - b, nil
}

func pow10(n uint8) uint64 {
	var r uint64 = 1
	for i := uint8(0); i < n; i++ {
		r *= 10
	}
	return r
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
