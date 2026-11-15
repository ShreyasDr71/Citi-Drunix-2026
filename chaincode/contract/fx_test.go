package contract

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// ---------------------------------------------------------------------------
// D7: attested reference rates

func TestPublishRate(t *testing.T) {
	w := newWorld(t)
	w.publishRate("USD", usdRate)
	rate := func(ccy string, micros int64, asOf time.Time) obj {
		return obj{"ccy": ccy, "rateMicros": micros, "asOf": model.Stamp(asOf)}
	}

	// Only the Network org's rate publisher attests.
	w.refused(codes.RoleNotPermitted, "bankA", "PublishRate", rate("USD", usdRate, t0))
	w.refused(codes.RoleNotPermitted, "ops", "PublishRate", rate("USD", usdRate, t0))

	w.refused(codes.BadRequest, "rates", "PublishRate", rate("INR", 1_000_000, t0))
	w.refused(codes.UnsupportedCurrency, "rates", "PublishRate", rate("JPY", 560_000, t0))
	w.refused(codes.InvalidAmount, "rates", "PublishRate", rate("USD", 0, t0))
	w.refused(codes.BadRequest, "rates", "PublishRate", rate("USD", usdRate, t0.Add(time.Minute)))
	// A rate never goes back in time.
	w.refused(codes.BadRequest, "rates", "PublishRate", rate("USD", usdRate, t0))
	w.now = t0.Add(time.Hour)
	w.must("rates", "PublishRate", rate("USD", 83_400_000, w.now))

	// Reference rates are public.
	got, err := w.query("bankB", "ReadRate", obj{"ccy": "USD"})
	if err != nil || got["rateMicros"] != float64(83_400_000) || got["pair"] != "USD/INR" || got["version"] != float64(2) {
		t.Fatalf("ReadRate: %v %v", got, err)
	}
	if _, err := w.query("bankB", "ReadRate", obj{"ccy": "EUR"}); err == nil || err.Code != codes.RateNotAttested {
		t.Fatalf("EUR: %v", err)
	}
	if _, err := w.query("bankB", "ReadRate", obj{"ccy": "INR"}); err == nil || err.Code != codes.UnsupportedCurrency {
		t.Fatalf("INR: %v", err)
	}
}

func TestForeignInvoiceRegistration(t *testing.T) {
	w := newWorld(t)
	w.publishRate("USD", usdRate)
	out := w.must("msme", "RegisterReceivable", w.usdInvoiceReq(50_000*usd))
	if out["realisationDue"] != "2027-08-02" || out["fxExposure"].(map[string]any)["capacity"] != float64(50_000*usd) {
		t.Fatalf("registered %v", out)
	}

	bad := w.usdInvoiceReq(50_000 * usd)
	delete(bad, "exportDate")
	w.refused(codes.BadRequest, "msme", "RegisterReceivable", bad)
	bad = w.usdInvoiceReq(50_000 * usd)
	bad["exportDate"] = "2026-11-16"
	w.refused(codes.BadRequest, "msme", "RegisterReceivable", bad)

	// A rate older than the workspace allows (24 h by default) is refused.
	w.now = t0.Add(25 * time.Hour)
	w.refused(codes.RateStale, "msme", "RegisterReceivable", w.usdInvoiceReq(50_000*usd))
	w.publishRate("USD", usdRate)
	w.must("msme", "RegisterReceivable", w.usdInvoiceReq(50_000*usd))
}

// ---------------------------------------------------------------------------
// Scenario B: same rule, export invoice

func TestHedgesAcrossBanksCannotExceedExposure(t *testing.T) {
	w := newWorld(t)
	w.publishRate("USD", usdRate)
	rcv := w.usdInvoice(50_000*usd, "bankA", "bankB")

	w.hedge("bankA", rcv, 40_000*usd)
	o := w.do("bankB", "BookHedge", obj{"receivableId": rcv, "amount": 30_000 * usd})
	if o.Code() != codes.HedgeExceedsExposure || !strings.Contains(o.Rejected.Detail, "available 1000000") {
		t.Fatalf("over-hedge: %s %v", o.Code(), o.Rejected)
	}
	w.hedge("bankB", rcv, 10_000*usd) // exactly what is open
	w.refused(codes.HedgeExceedsExposure, "bankB", "BookHedge", obj{"receivableId": rcv, "amount": 1})

	// Hedging and financing are separate claims on separate values: a fully
	// hedged invoice can still be financed in full.
	w.active("bankA", rcv, 50_000*usd)
	if r := w.receivable(rcv); r.FXExposure.Available() != 0 || r.Eligible.Available() != 0 {
		t.Fatalf("buckets %+v %+v", r.Eligible, r.FXExposure)
	}
}

func TestHedgeRules(t *testing.T) {
	w := newWorld(t)
	w.publishRate("USD", usdRate)
	rcv := w.usdInvoice(50_000*usd, "bankA")

	inr := w.acceptedInvoice("bankA")
	w.refused(codes.CurrencyMismatch, "bankA", "BookHedge", obj{"receivableId": inr, "amount": lakh})
	w.refused(codes.RoleNotPermitted, "msme", "BookHedge", obj{"receivableId": rcv, "amount": usd})
	w.refused(codes.InvalidAmount, "bankA", "BookHedge", obj{"receivableId": rcv, "amount": 0})

	// Consent names the purpose: financing consent is not hedging consent.
	w.refused(codes.NotAuthorisedBySupplier, "bankB", "BookHedge", obj{"receivableId": rcv, "amount": usd})
	w.consent(rcv, "bankB", model.ClaimFinancing)
	w.refused(codes.NotAuthorisedBySupplier, "bankB", "BookHedge", obj{"receivableId": rcv, "amount": usd})

	// The dealt forward rate is private; the claim carries the reference rate.
	terms := []byte(`{"forwardRateMicros":83900000,"settlementDate":"2027-01-29"}`)
	h := w.mustT("bankA", "BookHedge",
		obj{"receivableId": rcv, "amount": 20_000 * usd, "termsHash": sha256Hex(terms)},
		map[string][]byte{TransientTerms: terms})["id"].(string)
	c := w.claim(h)
	if c.Type != model.ClaimHedge || c.Bucket != model.BucketFXExposure || c.RefRateMicros != usdRate || c.TermsHash != sha256Hex(terms) {
		t.Fatalf("hedge %+v", c)
	}
	if bytes.Contains(w.l.Committed(model.ClaimKey(ws, h)), []byte("83900000")) {
		t.Fatal("forward rate leaked into public state")
	}
	if got := w.l.CommittedPrivate("bankATerms", model.TermsKey(ws, h)); !bytes.Equal(got, terms) {
		t.Fatalf("private collection holds %s", got)
	}

	// A hedge never changes banks.
	w.consent(rcv, "bankB", model.ClaimHedge)
	w.refused(codes.InvalidState, "bankA", "TransferClaim", obj{"claimId": h, "to": "bankB"})

	// Partial close returns exposure to every bank.
	w.must("bankA", "ReduceClaim", obj{"claimId": h, "amount": 5_000 * usd, "reason": model.ReasonPartialRepayment})
	if r := w.receivable(rcv); r.FXExposure.Claimed != 15_000*usd {
		t.Fatalf("exposure %+v", r.FXExposure)
	}

	// ReadHedge reads hedges only, need-to-know.
	if _, err := w.query("bankA", "ReadHedge", obj{"claimId": h}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.query("bankB", "ReadHedge", obj{"claimId": h}); err == nil || err.Code != codes.NotAParty {
		t.Fatalf("rival ReadHedge: %v", err)
	}
	fin := w.active("bankA", rcv, usd)
	for _, id := range []string{fin, "CLM-NOPE"} {
		if _, err := w.query("bankA", "ReadHedge", obj{"claimId": id}); err == nil || err.Code != codes.HedgeNotFound {
			t.Fatalf("ReadHedge %s: %v", id, err)
		}
	}

	// No hedge against a stale reference rate.
	w.now = t0.Add(25 * time.Hour)
	w.refused(codes.RateStale, "bankA", "BookHedge", obj{"receivableId": rcv, "amount": usd})
}

// ---------------------------------------------------------------------------
// Scenario D, export variant: realisation closes the hedges too

func TestRealisationClosesHedges(t *testing.T) {
	w := newWorld(t)
	w.publishRate("USD", usdRate)
	rcv := w.usdInvoice(50_000*usd, "bankA", "bankB")
	fin := w.active("bankA", rcv, 30_000*usd)
	hA := w.hedge("bankA", rcv, 40_000*usd)
	hB := w.hedge("bankB", rcv, 10_000*usd)

	// An export invoice is paid on a cross-border rail, in full.
	req := w.paymentReq(rcv, "bankA")
	req["source"] = model.SourceDomesticTransfer
	w.refused(codes.BadRequest, "buyer", "ReportPayment", req)
	req = w.paymentReq(rcv, "bankA")
	req["amt"] = obj{"ccy": "USD", "value": 49_999 * usd}
	w.refused(codes.RealisationMismatch, "buyer", "ReportPayment", req)
	req["amt"] = obj{"ccy": "INR", "value": 50_000 * usd}
	w.refused(codes.CurrencyMismatch, "buyer", "ReportPayment", req)

	uetr := w.paymentReq(rcv, "bankA")
	ev := w.must("buyer", "ReportPayment", uetr)["id"].(string)
	w.must("bankA", "ConfirmPayment", obj{"evidenceId": ev})
	for _, id := range []string{fin, hA, hB} {
		if c := w.claim(id); c.Status != model.ClaimSettled || c.Outstanding != 0 {
			t.Fatalf("claim %s after realisation %+v", id, c)
		}
	}
	if r := w.receivable(rcv); r.FXExposure.Claimed != 0 || r.Eligible.Claimed != 0 || r.Status != model.RcvPaid {
		t.Fatalf("invoice after realisation %+v", r)
	}

	// A replayed reference is refused, on any invoice.
	other := w.usdInvoice(10_000*usd, "bankA")
	uetr["receivableId"] = other
	uetr["amt"] = obj{"ccy": "USD", "value": 10_000 * usd}
	uetr["payee"] = "msme"
	w.refused(codes.DuplicatePaymentReference, "buyer", "ReportPayment", uetr)
}
