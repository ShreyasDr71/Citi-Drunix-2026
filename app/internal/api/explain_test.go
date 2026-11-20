package api

import (
	"strings"
	"testing"
	"time"

	"capitaljaal/app/internal/explain"
	"capitaljaal/app/internal/offledger"
	"capitaljaal/chaincode/model"
	"capitaljaal/chaincode/rules"
)

// Scenario 2: a ₹10 lakh invoice, ₹7 lakh financed by BankA; BankB asks for
// ₹5 lakh and is refused.
func scenario2(t *testing.T) (*Server, *world) {
	off, err := offledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{
		Block: 42,
		Receivables: []model.Receivable{{Base: model.Base{ID: "R1"}, Supplier: "msme", Buyer: "buyer",
			Amt: model.Amt{Ccy: model.INR, Value: 100000000}, Status: model.RcvAccepted, IssueDate: "2026-11-01", DueDate: "2026-12-30",
			Eligible: rules.Bucket{Capacity: 100000000, Claimed: 70000000}}},
		Consents: []model.Consent{{ReceivableID: "R1", Lender: "bankA", Purposes: []model.ClaimType{model.ClaimFinancing}, ExpiresAt: "2026-12-20T00:00:00Z"},
			{ReceivableID: "R1", Lender: "bankB", Purposes: []model.ClaimType{model.ClaimFinancing}, ExpiresAt: "2026-12-20T00:00:00Z"}},
		Claims: []model.Claim{{Base: model.Base{ID: "C1"}, ReceivableID: "R1", Holder: "bankA", Type: model.ClaimFinancing,
			Amt: model.Amt{Ccy: model.INR, Value: 70000000}, Outstanding: 70000000, Status: model.ClaimActive}},
	}
	return &Server{off: off}, w
}

// The refused lender's facts give the shortfall and the total it cannot
// see, and never name the other lender or its claim.
func TestRefusalFactsKeepNeedToKnow(t *testing.T) {
	s, w := scenario2(t)
	f := refusalFacts(s, as("bankB", w), refusalBody{Fn: "ReserveFinancing", Code: "INSUFFICIENT_AVAILABLE", ReceivableID: "R1", Amount: 50000000}).String()
	for _, want := range []string{"₹5,00,000", "available ₹3,00,000", "Claims not shown to you (financing or charges): ₹7,00,000", "larger than what is available by ₹2,00,000", "INSUFFICIENT_AVAILABLE"} {
		if !strings.Contains(f, want) {
			t.Errorf("facts lack %q:\n%s", want, f)
		}
	}
	for _, leak := range []string{"bankA", "BankA", "C1"} {
		if strings.Contains(f, leak) {
			t.Errorf("facts leak %q to BankB:\n%s", leak, f)
		}
	}
	// A reply that restates the facts passes the number check.
	if bad := explain.Check("- You asked for ₹5,00,000 but only ₹3 lakh is available; claims not shown to you total ₹7,00,000.", factsOf(s, w)); len(bad) != 0 {
		t.Errorf("unexpected %v", bad)
	}
}

func factsOf(s *Server, w *world) *explain.Facts {
	return refusalFacts(s, as("bankB", w), refusalBody{Fn: "ReserveFinancing", Code: "INSUFFICIENT_AVAILABLE", ReceivableID: "R1", Amount: 50000000})
}

// Each participant's summary facts follow its own screen: the supplier sees
// who holds each claim, the other lender sees only a total, the buyer sees
// no claims.
func TestPortfolioFactsPerViewer(t *testing.T) {
	s, w := scenario2(t)
	msme := portfolioFacts(s, as("msme", w)).String()
	if !strings.Contains(msme, "held by BankA") || !strings.Contains(msme, "Consent for BankB") {
		t.Errorf("the supplier sees every claim and consent on its invoices:\n%s", msme)
	}
	b := portfolioFacts(s, as("bankB", w)).String()
	if strings.Contains(b, "BankA") || strings.Contains(b, "bankA") || !strings.Contains(b, "not shown to you") {
		t.Errorf("BankB sees a total, never BankA:\n%s", b)
	}
	if !strings.Contains(b, "your own financing and charges on them ₹0") {
		t.Errorf("a lender's totals include its own exposure:\n%s", b)
	}
	buyer := portfolioFacts(s, as("buyer", w)).String()
	if strings.Contains(buyer, "held by") || strings.Contains(buyer, "BankA") {
		t.Errorf("the buyer sees no claims:\n%s", buyer)
	}
}

// A lender with no consent and no claim on an invoice learns nothing about it.
func TestRefusalWithoutVisibleInvoice(t *testing.T) {
	s, w := scenario2(t)
	w.Consents = w.Consents[:1] // BankB's consent gone
	f := refusalFacts(s, as("bankB", w), refusalBody{Fn: "ReserveFinancing", Code: "NOT_AUTHORISED_BY_SUPPLIER", ReceivableID: "R1", Amount: 50000000}).String()
	if strings.Contains(f, "₹10,00,000") || strings.Contains(f, "R1") || !strings.Contains(f, "No invoice details") {
		t.Errorf("facts reveal an invoice BankB cannot see:\n%s", f)
	}
}

// Scenario 3: a US$50,000 export invoice, US$40,000 hedged by BankA; BankB
// asks to hedge US$30,000. Rupee equivalents come from the attested
// reference rate, computed here, never from a bank's private forward rate.
func scenario3(t *testing.T, rateAge time.Duration) (*Server, *world) {
	s, _ := scenario2(t)
	w := &world{
		Block: 50,
		Receivables: []model.Receivable{{Base: model.Base{ID: "R3"}, Supplier: "exporter", Buyer: "usbuyer",
			Amt: model.Amt{Ccy: model.USD, Value: 5_000_000}, Status: model.RcvAccepted, IssueDate: "2026-11-01", DueDate: "2027-01-30",
			Eligible:   rules.Bucket{Capacity: 5_000_000},
			FXExposure: &rules.Bucket{Capacity: 5_000_000, Claimed: 4_000_000}}},
		Consents: []model.Consent{{ReceivableID: "R3", Lender: "bankB", Purposes: []model.ClaimType{model.ClaimHedge}, ExpiresAt: "2026-12-20T00:00:00Z"}},
		Claims: []model.Claim{{Base: model.Base{ID: "H1"}, ReceivableID: "R3", Holder: "bankA", Type: model.ClaimHedge,
			Amt: model.Amt{Ccy: model.USD, Value: 4_000_000}, Outstanding: 4_000_000, Status: model.ClaimActive, TermsHash: "abc"}},
		Rates: []model.RateFix{{Pair: "USD/INR", RateMicros: 83_250_000, AsOf: time.Now().Add(-rateAge).UTC().Format(time.RFC3339)}},
	}
	return s, w
}

func TestHedgeRefusalInRupees(t *testing.T) {
	s, w := scenario3(t, time.Minute)
	f := refusalFacts(s, as("bankB", w), refusalBody{Fn: "BookHedge", Code: "HEDGE_EXCEEDS_EXPOSURE", ReceivableID: "R3", Amount: 3_000_000})
	text := f.String()
	for _, want := range []string{"US$30,000", "unhedged US$10,000", "Hedges not shown to you: US$40,000", "by US$20,000",
		"Reference rate ₹83.25 per US$1", "invoice about ₹41,63,000", "unhedged about ₹8,33,000", "excess is about ₹16,65,000"} {
		if !strings.Contains(text, want) {
			t.Errorf("facts lack %q:\n%s", want, text)
		}
	}
	for _, leak := range []string{"bankA", "BankA", "H1", "83.90", "83.95"} {
		if strings.Contains(text, leak) {
			t.Errorf("facts leak %q:\n%s", leak, text)
		}
	}
	reply := "- You asked to hedge US$30,000 but only US$10,000 is unhedged, about ₹8,33,000 at the reference rate of ₹83.25.\n- The excess is US$20,000, about ₹16.65 lakh."
	if bad := explain.Check(reply, f); len(bad) != 0 {
		t.Errorf("a faithful reply must pass: %v", bad)
	}
	if bad := explain.Check("- That is about ₹16.7 lakh.", f); len(bad) != 1 {
		t.Errorf("a re-rounded conversion must fail: %v", bad)
	}
}

func TestStaleRateGivesNoRupees(t *testing.T) {
	s, w := scenario3(t, 48*time.Hour)
	text := refusalFacts(s, as("bankB", w), refusalBody{Fn: "BookHedge", Code: "HEDGE_EXCEEDS_EXPOSURE", ReceivableID: "R3", Amount: 3_000_000}).String()
	if strings.Contains(text, "₹") || !strings.Contains(text, "No current attested USD/INR reference rate") {
		t.Errorf("a stale rate must give no conversion:\n%s", text)
	}
}
