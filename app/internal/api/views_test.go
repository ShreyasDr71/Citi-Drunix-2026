package api

import (
	"testing"

	"capitaljaal/app/internal/cast"
	"capitaljaal/chaincode/model"
)

func as(id string, w *world) viewer {
	m, _ := cast.Get(id)
	return viewer{Member: m, w: w}
}

// A lender sees invoices it was consented to and only its own claims; the
// supplier sees every claim on its invoices; a buyer sees none (L1, L11).
func TestNeedToKnow(t *testing.T) {
	w := &world{
		Receivables: []model.Receivable{
			{Base: model.Base{ID: "R1"}, Supplier: "msme", Buyer: "buyer"},
			{Base: model.Base{ID: "R2"}, Supplier: "exporter", Buyer: "usbuyer"},
		},
		Consents: []model.Consent{{ReceivableID: "R1", Lender: "bankA"}, {ReceivableID: "R1", Lender: "bankB"}},
		Claims: []model.Claim{
			{Base: model.Base{ID: "C1"}, ReceivableID: "R1", Holder: "bankA", Type: model.ClaimFinancing},
			{Base: model.Base{ID: "C2"}, ReceivableID: "R1", Holder: "bankB", Type: model.ClaimPledge},
		},
	}
	a, b, msme, buyer := as("bankA", w), as("bankB", w), as("msme", w), as("buyer", w)
	if !a.seesReceivable(w.Receivables[0]) || a.seesReceivable(w.Receivables[1]) {
		t.Fatal("lender visibility follows consent")
	}
	if !a.seesClaim(w.Claims[0]) || a.seesClaim(w.Claims[1]) || !b.seesClaim(w.Claims[1]) {
		t.Fatal("a lender sees only its own claims")
	}
	if !msme.seesClaim(w.Claims[0]) || !msme.seesClaim(w.Claims[1]) {
		t.Fatal("the supplier sees every claim on its invoices")
	}
	if buyer.seesClaim(w.Claims[0]) || !buyer.seesReceivable(w.Receivables[0]) {
		t.Fatal("a buyer sees its invoices, not the claims")
	}
	if !a.otherLender("bankB") || a.otherLender("bankA") || msme.otherLender("bankB") {
		t.Fatal("only a lender is kept from another lender's identity")
	}
	if !mentionsOtherLender(a, "msme consented to bankB for [PLEDGE]") || mentionsOtherLender(a, "msme consented to bankA") {
		t.Fatal("audit redaction must catch another lender named in a summary")
	}
}

func TestFinancialYear(t *testing.T) {
	for in, want := range map[string]string{"2026-11-15": "2026-27", "2027-03-31": "2026-27", "2027-04-01": "2027-28"} {
		if got := financialYear(in); got != want {
			t.Errorf("financialYear(%s)=%s want %s", in, got, want)
		}
	}
}

func TestTermsAreCanonical(t *testing.T) {
	_, h1, _ := termsTransient(map[string]any{"b": 1, "a": "x"})
	_, h2, _ := termsTransient(map[string]any{"a": "x", "b": 1})
	if h1 != h2 || len(h1) != 64 {
		t.Fatal("terms hash must not depend on key order")
	}
}
