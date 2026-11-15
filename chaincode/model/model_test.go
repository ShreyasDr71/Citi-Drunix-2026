package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/rules"
)

func TestEveryClaimTypeDrawsOnOneBucket(t *testing.T) {
	want := map[ClaimType]BucketKind{
		ClaimFinancing: BucketEligible,
		ClaimPledge:    BucketEligible, // shares eligible value with financing
		ClaimHedge:     BucketFXExposure,
		ClaimCover:     BucketCover,
	}
	for ct, bk := range want {
		got, ok := ct.Bucket()
		if !ok || got != bk {
			t.Errorf("%s draws on %q, want %q", ct, got, bk)
		}
	}
	if _, ok := ClaimType("TOKEN").Bucket(); ok {
		t.Error("unknown claim type should have no bucket")
	}
}

func TestOpenStatuses(t *testing.T) {
	for s, open := range map[ClaimStatus]bool{
		ClaimReserved: true, ClaimActive: true,
		ClaimSettled: false, ClaimReleased: false, ClaimExpired: false, ClaimCancelled: false,
	} {
		if s.Open() != open {
			t.Errorf("%s.Open()=%v", s, !open)
		}
	}
}

func TestDomesticInvoiceHasNoFXExposureField(t *testing.T) {
	r := Receivable{
		Base:     Base{Doc: DocReceivable, WS: "w1", ID: "RCV-1"},
		Amt:      Amt{Ccy: INR, Value: 90_000_000},
		Eligible: rules.Bucket{Capacity: 90_000_000},
	}
	if r.IsForeign() {
		t.Fatal("INR invoice reported as foreign")
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "fxExposure") || strings.Contains(string(b), "exportDate") {
		t.Fatalf("domestic invoice JSON carries FX fields: %s", b)
	}
	r.Amt.Ccy = USD
	if !r.IsForeign() {
		t.Fatal("USD invoice not foreign")
	}
}

func TestAmtValidate(t *testing.T) {
	cases := []struct {
		a    Amt
		want codes.Code
	}{
		{Amt{INR, 1}, ""},
		{Amt{USD, 5_000_000}, ""},
		{Amt{INR, 0}, codes.InvalidAmount},
		{Amt{INR, -5}, codes.InvalidAmount},
		{Amt{"XYZ", 100}, codes.UnsupportedCurrency},
		{Amt{"", 100}, codes.UnsupportedCurrency},
	}
	for _, c := range cases {
		if got := codes.CodeOf(c.a.Validate()); got != c.want {
			t.Errorf("%+v: got %q want %q", c.a, got, c.want)
		}
	}
}

func TestToINR(t *testing.T) {
	// US$50,000.00 at 83.250000 = Rs 41,62,500.00
	got, err := ToINR(5_000_000, 83_250_000)
	if err != nil || got != 416_250_000 {
		t.Fatalf("got %d, %v", got, err)
	}
	// Rounds down: 1 cent at 83.255555 = 0.83255555 rupees -> 83 paise.
	if got, _ := ToINR(1, 83_255_555); got != 83 {
		t.Fatalf("rounding: got %d", got)
	}
	// Large amounts don't overflow int64 in the intermediate product.
	if _, err := ToINR(1<<40, 90_000_000); err != nil {
		t.Fatalf("large amount: %v", err)
	}
	if _, err := ToINR(1<<62, 90_000_000); !errors.Is(err, codes.Of(codes.InvalidAmount)) {
		t.Fatalf("overflow should be refused, got %v", err)
	}
	if _, err := ToINR(100, 0); err == nil {
		t.Fatal("zero rate accepted")
	}
}

func TestKeysAreDeterministicAndDistinct(t *testing.T) {
	keys := []string{
		ParticipantKey("w1", "x"), IdentityKey("w1", "x"), ConfigKey("w1"), ReceivableKey("w1", "x"),
		InvoiceFPKey("w1", "x"), ConsentKey("w1", "x", "y"), ClaimKey("w1", "x"), GuaranteeKey("w1", "x"),
		EvidenceKey("w1", "x"), PaymentRefKey("w1", "x"), RateFixKey("w1", "x"), TermsKey("w1", "x"), AuditKey("w1", "x"),
	}
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			t.Fatalf("key collision: %s", k)
		}
		seen[k] = true
		if strings.ContainsRune(k, 0) {
			t.Fatalf("key %q contains NUL, which a SQL text column rejects", k)
		}
	}
	if ReceivableKey("w1", "x") == ReceivableKey("w2", "x") {
		t.Fatal("workspaces share a key")
	}
}

func TestValidIDRejectsSeparators(t *testing.T) {
	for _, id := range []string{"", "a~b", "a b", strings.Repeat("a", 65), "-lead"} {
		if ValidID("id", id) == nil {
			t.Errorf("%q accepted", id)
		}
	}
	for _, id := range []string{"w1", "RCV-1A2B", "demo.ws_01"} {
		if err := ValidID("id", id); err != nil {
			t.Errorf("%q rejected: %v", id, err)
		}
	}
}

func TestValidDigest(t *testing.T) {
	good := strings.Repeat("ab", 32)
	if err := ValidDigest("fp", good); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", strings.ToUpper(good), good[:63], good + "0"} {
		if ValidDigest("fp", d) == nil {
			t.Errorf("%q accepted", d)
		}
	}
}

func TestNewIDIsStablePerTransaction(t *testing.T) {
	a, b := NewID("CLM", "tx1", "0"), NewID("CLM", "tx1", "0")
	if a != b {
		t.Fatal("same inputs gave different IDs")
	}
	if a == NewID("CLM", "tx2", "0") || a == NewID("CLM", "tx1", "1") {
		t.Fatal("different inputs gave the same ID")
	}
	if ValidID("id", a) != nil {
		t.Fatalf("generated ID %q is not a valid ID", a)
	}
}

func TestPastDueIncludesTheDueDate(t *testing.T) {
	due := "2026-12-31"
	at := func(s string) time.Time { tm, _ := time.Parse(time.RFC3339, s); return tm }
	if PastDue(due, at("2026-12-31T23:59:59Z")) {
		t.Fatal("invoice is overdue on its due date")
	}
	if !PastDue(due, at("2027-01-01T00:00:00Z")) {
		t.Fatal("invoice not overdue the day after")
	}
	if !PastDue("garbage", at("2026-01-01T00:00:00Z")) {
		t.Fatal("bad date should fail closed")
	}
}

func TestConsentAllows(t *testing.T) {
	c := Consent{Purposes: []ClaimType{ClaimFinancing}, ExpiresAt: "2026-12-01T00:00:00Z"}
	now := "2026-11-15T10:00:00Z"
	if !c.Allows(ClaimFinancing, now) {
		t.Fatal("valid consent refused")
	}
	if c.Allows(ClaimPledge, now) {
		t.Fatal("consent allowed a purpose it does not name")
	}
	if c.Allows(ClaimFinancing, "2026-12-01T00:00:00Z") {
		t.Fatal("consent allowed at its expiry instant")
	}
	c.WithdrawnAt = now
	if c.Allows(ClaimFinancing, now) {
		t.Fatal("withdrawn consent still allows")
	}
}

func TestTermsCollections(t *testing.T) {
	for msp, want := range map[string]string{"BankAMSP": "bankATerms", "BankBMSP": "bankBTerms"} {
		if got, ok := TermsCollection(msp); !ok || got != want {
			t.Errorf("%s -> %q", msp, got)
		}
	}
	if _, ok := TermsCollection("TradeMSP"); ok {
		t.Error("Trade has no terms collection of its own")
	}
}

func TestRealisationDueDate(t *testing.T) {
	for export, want := range map[string]string{
		"2026-11-02": "2027-08-02",
		"2026-05-31": "2027-02-28", // clamped, not rolled into March
		"2027-05-31": "2028-02-29", // leap year
		"2026-04-30": "2027-01-30",
	} {
		d, _ := time.Parse(time.DateOnly, export)
		if got := RealisationDueDate(d); got != want {
			t.Errorf("%s: got %s, want %s", export, got, want)
		}
	}
}
