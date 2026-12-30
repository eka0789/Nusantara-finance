package txengine

import (
	"testing"
)

func TestStateMachineTransitions(t *testing.T) {
	valid := [][2]string{
		{StatusCreated, StatusValidating},
		{StatusCreated, StatusCancelled},
		{StatusCreated, StatusFailed},
		{StatusValidating, StatusPending},
		{StatusValidating, StatusProcessing},
		{StatusValidating, StatusFailed},
		{StatusValidating, StatusCancelled},
		{StatusPending, StatusProcessing},
		{StatusPending, StatusCancelled},
		{StatusPending, StatusFailed},
		{StatusPending, StatusUnknown},
		{StatusProcessing, StatusCompleted},
		{StatusProcessing, StatusFailed},
		{StatusProcessing, StatusUnknown},
		{StatusUnknown, StatusCompleted},
		{StatusUnknown, StatusFailed},
		{StatusUnknown, StatusReversed},
		{StatusCompleted, StatusReversed},
	}
	for _, pair := range valid {
		if !CanTransition(pair[0], pair[1]) {
			t.Fatalf("expected transition %s -> %s to be allowed", pair[0], pair[1])
		}
	}

	invalid := [][2]string{
		{StatusCreated, StatusCompleted},
		{StatusCreated, StatusReversed},
		{StatusPending, StatusCompleted},
		{StatusCompleted, StatusPending},
		{StatusCompleted, StatusCancelled},
		{StatusCompleted, StatusFailed},
		{StatusFailed, StatusProcessing},
		{StatusCancelled, StatusPending},
		{StatusReversed, StatusCompleted},
	}
	for _, pair := range invalid {
		if CanTransition(pair[0], pair[1]) {
			t.Fatalf("expected transition %s -> %s to be forbidden", pair[0], pair[1])
		}
	}

	for _, term := range []string{StatusFailed, StatusCancelled, StatusReversed} {
		if !IsTerminal(term) {
			t.Fatalf("expected %s to be terminal", term)
		}
	}
}

func TestCalculateFee(t *testing.T) {
	fixed, err := CalculateFee(50_000, FeeSchedule{FeeMode: FeeModeFixed, FixedFee: 2_500})
	if err != nil || fixed != 2_500 {
		t.Fatalf("fixed fee: got %d err=%v, want 2500", fixed, err)
	}

	// 50 bps (0.50%) of 1,000,000 = 5,000, clamped by min 1,000 / max 50,000.
	bps, err := CalculateFee(1_000_000, FeeSchedule{FeeMode: FeeModeBPS, BPS: 50, MinFee: 1_000, MaxFee: 50_000})
	if err != nil || bps != 5_000 {
		t.Fatalf("bps fee: got %d err=%v, want 5000", bps, err)
	}

	// Clamped to min_fee.
	minClamped, err := CalculateFee(10_000, FeeSchedule{FeeMode: FeeModeBPS, BPS: 50, MinFee: 1_000, MaxFee: 50_000})
	if err != nil || minClamped != 1_000 {
		t.Fatalf("min-clamped fee: got %d err=%v, want 1000", minClamped, err)
	}

	// Clamped to max_fee.
	maxClamped, err := CalculateFee(50_000_000, FeeSchedule{FeeMode: FeeModeBPS, BPS: 50, MinFee: 1_000, MaxFee: 50_000})
	if err != nil || maxClamped != 50_000 {
		t.Fatalf("max-clamped fee: got %d err=%v, want 50000", maxClamped, err)
	}

	// Hybrid: fixed 500 + 25 bps of 100,000 (250) = 750.
	hybrid, err := CalculateFee(100_000, FeeSchedule{FeeMode: FeeModeHybrid, FixedFee: 500, BPS: 25})
	if err != nil || hybrid != 750 {
		t.Fatalf("hybrid fee: got %d err=%v, want 750", hybrid, err)
	}
}
