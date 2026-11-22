package api

import (
	"strings"
	"testing"

	"capitaljaal/chaincode/model"
)

// A lender sees an MSME's record only while it holds a live consent from
// that MSME; a withdrawn or expired consent, or one from another MSME, is
// not enough.
func TestConsentedBy(t *testing.T) {
	w := &world{
		Receivables: []model.Receivable{{Base: model.Base{ID: "R1"}, Supplier: "msme"}, {Base: model.Base{ID: "R2"}, Supplier: "exporter"}},
		Consents: []model.Consent{
			{ReceivableID: "R1", Lender: "bankA", ExpiresAt: stamp(24 * 3600e9)},
			{ReceivableID: "R1", Lender: "bankB", ExpiresAt: stamp(24 * 3600e9), WithdrawnAt: stamp(0)},
			{ReceivableID: "R2", Lender: "bankB", ExpiresAt: stamp(-1e9)},
		},
	}
	if !as("bankA", w).consentedBy("msme") {
		t.Error("bankA has a live consent from msme")
	}
	if as("bankB", w).consentedBy("msme") {
		t.Error("bankB's consent was withdrawn")
	}
	if as("bankB", w).consentedBy("exporter") {
		t.Error("bankB's consent from exporter expired")
	}
	if as("bankA", w).consentedBy("exporter") {
		t.Error("bankA has no consent from exporter")
	}
}

// UPI is offered only up to its general limit; RTGS is named only from its
// minimum; a foreign invoice gets the cross-border rails.
func TestRails(t *testing.T) {
	names := func(r model.Receivable) string {
		var out []string
		for _, x := range railsFor(r, payView{Account: map[string]string{"upi": "x@testupi"}, Reference: "JAAL/1"}) {
			out = append(out, x.Name)
		}
		return strings.Join(out, "; ")
	}
	small := names(model.Receivable{Amt: model.Amt{Ccy: model.INR, Value: 50_000 * 100}})
	if !strings.Contains(small, "UPI") || strings.Contains(small, "RTGS") {
		t.Errorf("₹50,000: %s", small)
	}
	big := names(model.Receivable{Amt: model.Amt{Ccy: model.INR, Value: 12 * lakh}})
	if strings.Contains(big, "UPI") || !strings.Contains(big, "RTGS") || !strings.Contains(big, "NACH") {
		t.Errorf("₹12 lakh: %s", big)
	}
	usd := names(model.Receivable{Amt: model.Amt{Ccy: model.USD, Value: 20_000 * usd}})
	if !strings.Contains(usd, "SWIFT") || strings.Contains(usd, "NACH") {
		t.Errorf("US$20,000: %s", usd)
	}
}

// The collection account is stable per invoice and marked as simulated.
func TestSimulatedAccount(t *testing.T) {
	a, b := simulatedAccount("ws", "bankA", "R1"), simulatedAccount("ws", "bankA", "R1")
	if a["accountNumber"] != b["accountNumber"] || len(a["accountNumber"]) != 16 || len(a["ifsc"]) != 11 || a["simulated"] != "true" {
		t.Errorf("%v", a)
	}
	if simulatedAccount("ws", "bankA", "R2")["accountNumber"] == a["accountNumber"] {
		t.Error("two invoices share a collection account")
	}
}
