package money

import (
	"errors"
	"math"
	"testing"
)

func TestLookupCurrencyAndPrecision(t *testing.T) {
	idr, err := LookupCurrency("idr")
	if err != nil || idr.Code != "IDR" || idr.Precision != 0 {
		t.Fatalf("unexpected IDR spec: %+v err=%v", idr, err)
	}
	usd, err := LookupCurrency("USD")
	if err != nil || usd.Code != "USD" || usd.Precision != 2 {
		t.Fatalf("unexpected USD spec: %+v err=%v", usd, err)
	}
	bhd, err := LookupCurrency("BHD")
	if err != nil || bhd.Code != "BHD" || bhd.Precision != 3 {
		t.Fatalf("unexpected BHD spec: %+v err=%v", bhd, err)
	}
	if _, err := LookupCurrency("XYZ"); !errors.Is(err, ErrUnsupportedCurrency) {
		t.Fatalf("expected ErrUnsupportedCurrency, got %v", err)
	}
}

func TestMoneyArithmeticAndOverflow(t *testing.T) {
	a, err := Positive(50000, "IDR")
	if err != nil {
		t.Fatalf("Positive: %v", err)
	}
	b, err := Positive(25000, "IDR")
	if err != nil {
		t.Fatalf("Positive: %v", err)
	}
	sum, err := a.Add(b)
	if err != nil || sum.Amount != 75000 {
		t.Fatalf("Add: %+v err=%v", sum, err)
	}
	diff, err := a.Sub(b)
	if err != nil || diff.Amount != 25000 {
		t.Fatalf("Sub: %+v err=%v", diff, err)
	}

	usd, _ := Positive(100, "USD")
	if _, err := a.Add(usd); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("expected ErrCurrencyMismatch, got %v", err)
	}
	if _, err := Positive(0, "IDR"); !errors.Is(err, ErrNonPositiveAmount) {
		t.Fatalf("expected ErrNonPositiveAmount for zero, got %v", err)
	}
	if _, err := SafeAdd(math.MaxInt64, 1); !errors.Is(err, ErrOverflow) {
		t.Fatalf("expected ErrOverflow on SafeAdd, got %v", err)
	}
	if _, err := SafeSub(math.MinInt64, 1); !errors.Is(err, ErrOverflow) {
		t.Fatalf("expected ErrOverflow on SafeSub, got %v", err)
	}
}

func TestFormatAndParseMajor(t *testing.T) {
	cases := []struct {
		currency  string
		input     string
		minor     int64
		formatted string
	}{
		{"IDR", "150000", 150000, "150000"},
		{"USD", "125.5", 12550, "125.50"},
		{"USD", "-0.05", -5, "-0.05"},
		{"BHD", "10.025", 10025, "10.025"},
		{"JPY", "0", 0, "0"},
	}
	for _, tc := range cases {
		m, err := ParseMajor(tc.input, tc.currency)
		if err != nil {
			t.Fatalf("ParseMajor(%q, %s): %v", tc.input, tc.currency, err)
		}
		if m.Amount != tc.minor {
			t.Fatalf("ParseMajor(%q, %s) = %d, want %d", tc.input, tc.currency, m.Amount, tc.minor)
		}
		out, err := m.FormatMajor()
		if err != nil || out != tc.formatted {
			t.Fatalf("FormatMajor(%+v) = %q err=%v, want %q", m, out, err, tc.formatted)
		}
	}

	if _, err := ParseMajor("100.5", "IDR"); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("IDR must reject decimals, got %v", err)
	}
	if _, err := ParseMajor("10.123", "USD"); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("USD must reject 3 decimals, got %v", err)
	}
}
