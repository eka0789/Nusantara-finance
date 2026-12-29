package financial

import (
	"errors"
	"math"
	"testing"

	"github.com/google/uuid"
)

func TestValidateJournalRequest(t *testing.T) {
	a := uuid.NewString()
	b := uuid.NewString()

	valid := PostJournalRequest{
		JournalType: JournalTypePosting,
		Currency:    "IDR",
		Description: "Balanced posting",
		Entries: []JournalEntryInput{
			{LedgerAccountID: a, Side: SideDebit, Amount: 1000},
			{LedgerAccountID: b, Side: SideCredit, Amount: 1000},
		},
	}
	if err := validateJournalRequest(valid); err != nil {
		t.Fatalf("expected valid journal, got %v", err)
	}

	// Single entry rejected.
	oneLeg := valid
	oneLeg.Entries = valid.Entries[:1]
	if err := validateJournalRequest(oneLeg); !errors.Is(err, ErrUnbalancedJournal) {
		t.Fatalf("expected ErrUnbalancedJournal for 1 leg, got %v", err)
	}

	// Unbalanced rejected.
	unbal := valid
	unbal.Entries = []JournalEntryInput{
		{LedgerAccountID: a, Side: SideDebit, Amount: 1000},
		{LedgerAccountID: b, Side: SideCredit, Amount: 999},
	}
	if err := validateJournalRequest(unbal); !errors.Is(err, ErrUnbalancedJournal) {
		t.Fatalf("expected ErrUnbalancedJournal, got %v", err)
	}

	// Non-positive amount rejected.
	zeroAmt := valid
	zeroAmt.Entries = []JournalEntryInput{
		{LedgerAccountID: a, Side: SideDebit, Amount: 0},
		{LedgerAccountID: b, Side: SideCredit, Amount: 0},
	}
	if err := validateJournalRequest(zeroAmt); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for 0 amount, got %v", err)
	}

	// Unsupported currency rejected.
	badCur := valid
	badCur.Currency = "ZZZ"
	if err := validateJournalRequest(badCur); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad currency, got %v", err)
	}

	// Overflow rejected.
	overflow := valid
	overflow.Entries = []JournalEntryInput{
		{LedgerAccountID: a, Side: SideDebit, Amount: math.MaxInt64},
		{LedgerAccountID: a, Side: SideDebit, Amount: 1},
		{LedgerAccountID: b, Side: SideCredit, Amount: math.MaxInt64},
	}
	if err := validateJournalRequest(overflow); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for overflow, got %v", err)
	}
}
