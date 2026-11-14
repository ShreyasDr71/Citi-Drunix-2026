package codes

import (
	"errors"
	"fmt"
	"regexp"
	"testing"
)

var codeShape = regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)

func TestEveryCodeIsWellFormedAndExplained(t *testing.T) {
	for _, c := range All() {
		info, _ := Lookup(c)
		if !codeShape.MatchString(string(c)) {
			t.Errorf("%q is not UPPER_SNAKE", c)
		}
		if len(info.Reason) < 10 {
			t.Errorf("%s has no plain-language reason", c)
		}
		if info.Phase != Endorse && info.Phase != Commit {
			t.Errorf("%s has phase %q", c, info.Phase)
		}
	}
}

// The parity checklist names these codes; each must exist in the catalogue.
func TestParityCodesAreCatalogued(t *testing.T) {
	want := []Code{
		"INSUFFICIENT_AVAILABLE", "MVCC_READ_CONFLICT", "NOT_THE_BUYER", "RECEIVABLE_NOT_ELIGIBLE",
		"RECEIVABLE_PAST_DUE", "RECEIVABLE_DISPUTED", "NOT_AUTHORISED_BY_SUPPLIER",
		"GUARANTEE_COVERAGE_EXHAUSTED", "COVERAGE_RATIO_EXCEEDED", "GUARANTEE_ALREADY_ATTACHED",
		"GUARANTEE_MSME_MISMATCH", "NOT_THE_BENEFICIARY", "GUARANTEE_NOT_ACTIVE", "GUARANTEE_NOT_TRANSFERABLE",
		"DUPLICATE_PAYMENT_REFERENCE", "PAYEE_NOT_ENTITLED", "NOT_THE_PAYEE", "SETTLEMENT_ALREADY_APPLIED",
		"SETTLEMENT_PENDING", "NOT_THE_HOLDER", "EXCEEDS_OUTSTANDING", "ASSIGNED_TO_FINANCIER",
		"RESERVATION_EXPIRED", "RESERVATION_NOT_EXPIRED", "TOO_MANY_OPEN_RESERVATIONS", "EXCEEDS_RESERVATION",
		"DUPLICATE_INVOICE", "TERMS_HASH_MISMATCH", "PRIVATE_DATA_UNAVAILABLE", "STALE_VERSION",
		"UNREGISTERED_IDENTITY", "ADMIN_REQUIRED", "ROLE_NOT_PERMITTED", "IDENTITY_ALREADY_REGISTERED",
		"WRONG_PARTICIPANT_ROLE", "UNKNOWN_PARTICIPANT", "ALREADY_EXISTS", "BAD_REQUEST",
		"CANCEL_NOT_PERMITTED", "CLAIM_NOT_FOUND", "GUARANTEE_NOT_FOUND", "HAS_ENCUMBRANCES", "INTERNAL",
		"INVALID_AMOUNT", "INVALID_STATE", "NOT_A_PARTY", "NOT_FOUND", "NOT_THE_SUPPLIER", "NOT_YET_DUE",
		"RESERVATION_NOT_FOUND", "SETTLEMENT_NOT_FOUND", "UNKNOWN_FUNCTION", "UNSUPPORTED_CURRENCY",
		"HEDGE_EXCEEDS_EXPOSURE", "HEDGE_NOT_FOUND", "RATE_NOT_ATTESTED", "RATE_STALE",
		"PLEDGE_EXCEEDS_AVAILABLE", "CURRENCY_MISMATCH", "REALISATION_MISMATCH", "ENDORSEMENT_POLICY_FAILURE",
	}
	for _, c := range want {
		if _, ok := Lookup(c); !ok {
			t.Errorf("parity code %s missing from catalogue", c)
		}
	}
}

func TestErrorsIsMatchesByCode(t *testing.T) {
	err := fmt.Errorf("reserve: %w", New(InsufficientAvailable, "asked 5L, 3L left"))
	if !errors.Is(err, Of(InsufficientAvailable)) {
		t.Fatal("errors.Is should match on code")
	}
	if errors.Is(err, Of(NotTheHolder)) {
		t.Fatal("errors.Is matched a different code")
	}
	if CodeOf(err) != InsufficientAvailable {
		t.Fatalf("CodeOf=%s", CodeOf(err))
	}
}

func TestUncataloguedErrorsBecomeInternal(t *testing.T) {
	if CodeOf(errors.New("boom")) != Internal {
		t.Fatal("plain error should be INTERNAL")
	}
	if CodeOf(Of("MADE_UP_CODE")) != Internal {
		t.Fatal("uncatalogued code should be INTERNAL")
	}
	if w := Wrap(errors.New("boom")); w.Code != Internal || w.Detail != "boom" {
		t.Fatalf("Wrap=%+v", w)
	}
}

func TestWireRoundTrip(t *testing.T) {
	e := New(HedgeExceedsExposure, "only USD 10,000 open")
	got := Parse(e.JSON())
	if got.Code != e.Code || got.Detail != e.Detail {
		t.Fatalf("round trip: %+v", got)
	}
	if Parse("not json").Code != Internal {
		t.Fatal("unparseable message should be INTERNAL")
	}
}
