package contract

import (
	"encoding/json"
	"slices"
	"testing"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// ---------------------------------------------------------------------------
// B6: two-sided payment evidence, reference used once, paid to the holder

func TestUnfinancedInvoiceIsPaidToItsSupplier(t *testing.T) {
	w := newWorld(t)
	rcv := w.acceptedInvoice("bankA")
	w.refused(codes.PayeeNotEntitled, "buyer", "ReportPayment", w.paymentReq(rcv, "bankA"))
	ev := w.reportPayment(rcv, "msme")
	w.must("msme", "ConfirmPayment", obj{"evidenceId": ev})
	r := w.receivable(rcv)
	if r.Status != model.RcvPaid || r.PaidAt == "" || r.PendingEvidence != "" {
		t.Fatalf("after confirm %+v", r)
	}
	// A paid invoice takes no new claims and no second payment.
	w.refused(codes.ReceivableNotEligible, "bankA", "ReserveFinancing", obj{"receivableId": rcv, "amount": 1})
	w.refused(codes.SettlementAlreadyApplied, "buyer", "ReportPayment", w.paymentReq(rcv, "msme"))
}

func TestPaymentEvidenceIsTwoSided(t *testing.T) {
	w := newWorld(t)
	rcv := w.acceptedInvoice("bankA", "bankB")
	fin := w.active("bankA", rcv, ask6L)
	res := w.reserve("bankB", rcv, 2*lakh)

	// Only the buyer reports, for the whole invoice, in its currency, by a
	// known rail.
	w.refused(codes.NotTheBuyer, "msme", "ReportPayment", w.paymentReq(rcv, "bankA"))
	req := w.paymentReq(rcv, "bankA")
	req["amt"] = obj{"ccy": "INR", "value": inv9L - 1}
	w.refused(codes.InvalidAmount, "buyer", "ReportPayment", req)
	req["amt"] = obj{"ccy": "USD", "value": inv9L}
	w.refused(codes.CurrencyMismatch, "buyer", "ReportPayment", req)
	req = w.paymentReq(rcv, "bankA")
	req["source"] = "CASH_IN_ENVELOPE"
	w.refused(codes.BadRequest, "buyer", "ReportPayment", req)
	req = w.paymentReq(rcv, "bankA")
	req["refHash"] = "UTR-HDFC-123456" // a raw reference never reaches the ledger
	w.refused(codes.BadRequest, "buyer", "ReportPayment", req)

	// Financed: payment is owed to the financier, not the supplier, and not
	// to a lender that only has a reservation.
	w.refused(codes.AssignedToFinancier, "buyer", "ReportPayment", w.paymentReq(rcv, "msme"))
	w.refused(codes.PayeeNotEntitled, "buyer", "ReportPayment", w.paymentReq(rcv, "bankB"))
	w.refused(codes.UnknownParticipant, "buyer", "ReportPayment", w.paymentReq(rcv, "nobody"))

	used := w.paymentReq(rcv, "bankA")
	ev := w.must("buyer", "ReportPayment", used)["id"].(string)
	if e := w.evidence(ev); e.Status != model.EvidencePending || e.Dbtr != "buyer" || e.Cdtr != "bankA" {
		t.Fatalf("evidence %+v", e)
	}

	// While pending, nothing on the invoice moves.
	w.refused(codes.SettlementPending, "buyer", "ReportPayment", w.paymentReq(rcv, "bankA"))
	w.refused(codes.SettlementPending, "bankB", "ReserveFinancing", obj{"receivableId": rcv, "amount": 1})
	w.refused(codes.SettlementPending, "bankB", "CommitReservation", obj{"claimId": res, "amount": lakh})
	w.refused(codes.SettlementPending, "bankA", "ReduceClaim", obj{"claimId": fin, "amount": 1, "reason": model.ReasonPartialRepayment})
	w.refused(codes.SettlementPending, "bankA", "ReleaseClaim", obj{"claimId": fin, "reason": model.ReasonCorrection})
	w.refused(codes.SettlementPending, "msme", "CancelReceivable", obj{"receivableId": rcv})
	w.refused(codes.SettlementPending, "buyer", "DisputeReceivable", obj{"receivableId": rcv})

	// Only the payee decides.
	w.refused(codes.NotThePayee, "bankB", "ConfirmPayment", obj{"evidenceId": ev})
	w.refused(codes.NotThePayee, "buyer", "ConfirmPayment", obj{"evidenceId": ev})
	w.refused(codes.NotThePayee, "msme", "RejectPayment", obj{"evidenceId": ev})
	w.refused(codes.SettlementNotFound, "bankA", "ConfirmPayment", obj{"evidenceId": "EVD-NOPE"})

	// Rejection unfreezes the invoice; the reference stays spent.
	w.must("bankA", "RejectPayment", obj{"evidenceId": ev})
	w.refused(codes.SettlementAlreadyApplied, "bankA", "RejectPayment", obj{"evidenceId": ev})
	w.refused(codes.SettlementAlreadyApplied, "bankA", "ConfirmPayment", obj{"evidenceId": ev})
	if r := w.receivable(rcv); r.PendingEvidence != "" || r.Status != model.RcvAccepted {
		t.Fatalf("after reject %+v", r)
	}
	w.refused(codes.DuplicatePaymentReference, "buyer", "ReportPayment", used)

	// Need to know: payer, payee and supplier read the evidence.
	for _, who := range []string{"buyer", "bankA", "msme"} {
		if _, err := w.query(who, "ReadPaymentEvidence", obj{"evidenceId": ev}); err != nil {
			t.Fatalf("%s ReadPaymentEvidence: %v", who, err)
		}
	}
	if _, err := w.query("bankB", "ReadPaymentEvidence", obj{"evidenceId": ev}); err == nil || err.Code != codes.NotAParty {
		t.Fatalf("bankB ReadPaymentEvidence: %v", err)
	}

	// A fresh reference, confirmed: the financing settles, the open
	// reservation is cancelled, the invoice is paid.
	ev2 := w.reportPayment(rcv, "bankA")
	w.must("bankA", "ConfirmPayment", obj{"evidenceId": ev2})
	w.refused(codes.SettlementAlreadyApplied, "bankA", "ConfirmPayment", obj{"evidenceId": ev2})
	if c := w.claim(fin); c.Status != model.ClaimSettled || c.Outstanding != 0 || c.EvidenceID != ev2 {
		t.Fatalf("financing after confirm %+v", c)
	}
	if c := w.claim(res); c.Status != model.ClaimCancelled {
		t.Fatalf("reservation after confirm %+v", c)
	}
	if r := w.receivable(rcv); r.Status != model.RcvPaid || r.Eligible.Claimed != 0 || r.OpenReservations != 0 {
		t.Fatalf("invoice after confirm %+v", r)
	}
}

func TestPaymentGoesToTheCurrentHolder(t *testing.T) {
	w := newWorld(t)
	rcv := w.acceptedInvoice("bankA", "bankB")
	fin := w.active("bankA", rcv, ask6L)
	w.must("bankA", "TransferClaim", obj{"claimId": fin, "to": "bankB"})
	w.refused(codes.PayeeNotEntitled, "buyer", "ReportPayment", w.paymentReq(rcv, "bankA"))
	ev := w.reportPayment(rcv, "bankB")
	w.refused(codes.NotThePayee, "bankA", "ConfirmPayment", obj{"evidenceId": ev})
	w.must("bankB", "ConfirmPayment", obj{"evidenceId": ev})
}

func TestOnlyAcceptedInvoicesArePaidOnNetwork(t *testing.T) {
	w := newWorld(t)
	id := w.must("msme", "RegisterReceivable", w.invoiceReq(inv9L))["id"].(string)
	w.refused(codes.ReceivableNotEligible, "buyer", "ReportPayment", w.paymentReq(id, "msme"))
	w.must("buyer", "AcceptReceivable", obj{"receivableId": id})
	w.must("buyer", "DisputeReceivable", obj{"receivableId": id})
	w.refused(codes.ReceivableDisputed, "buyer", "ReportPayment", w.paymentReq(id, "msme"))
}

// ---------------------------------------------------------------------------
// B7 / scenario D: money arrives, everything releases in one transaction

func TestConfirmationReleasesEverythingAtomically(t *testing.T) {
	w := newWorld(t)
	g := w.issueGuarantee("bankA", 10*lakh, 8000, false)
	rcv := w.acceptedInvoice("bankA", "bankB")
	finA1 := w.active("bankA", rcv, 4*lakh)
	finA2 := w.active("bankA", rcv, 3*lakh)
	finB := w.active("bankB", rcv, 2*lakh)
	covA1 := w.attachCover("bankA", finA1, g, 3*lakh)
	covA2 := w.attachCover("bankA", finA2, g, 2*lakh) // same guarantee twice

	ev := w.reportPayment(rcv, "bankA")
	h0 := len(w.l.Events())
	w.must("bankA", "ConfirmPayment", obj{"evidenceId": ev})

	// One transaction, one audit event, naming every record it closed.
	evs := w.l.Events()
	if len(evs) != h0+1 {
		t.Fatalf("confirmation took %d events", len(evs)-h0)
	}
	var ae model.AuditEvent
	if err := json.Unmarshal(evs[len(evs)-1].Payload, &ae); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, ch := range ae.Changes {
		keys = append(keys, ch.Key)
	}
	for _, k := range []string{
		model.ClaimKey(ws, finA1), model.ClaimKey(ws, covA1), model.ClaimKey(ws, finA2), model.ClaimKey(ws, covA2),
		model.ClaimKey(ws, finB), model.GuaranteeKey(ws, g), model.ReceivableKey(ws, rcv), model.EvidenceKey(ws, ev),
	} {
		if !slices.Contains(keys, k) {
			t.Fatalf("confirmation did not write %s; wrote %v", k, keys)
		}
	}
	if len(keys) != 8 {
		t.Fatalf("confirmation wrote %d records: %v", len(keys), keys)
	}

	for _, id := range []string{finA1, finA2, finB, covA1, covA2} {
		if c := w.claim(id); c.Status != model.ClaimSettled || c.Outstanding != 0 || c.EvidenceID != ev {
			t.Fatalf("claim %s after confirm %+v", id, c)
		}
	}
	if gt := w.guarantee(g); gt.Cover.Claimed != 0 {
		t.Fatalf("guarantee still has %d drawn", gt.Cover.Claimed)
	}
	if e := w.evidence(ev); e.Status != model.EvidenceConfirmed || len(e.Closed) != 5 || e.ResolvedAt == "" {
		t.Fatalf("evidence %+v", e)
	}
	// The freed cover is drawable again on another invoice.
	rcv2 := w.acceptedInvoice("bankA")
	w.attachCover("bankA", w.active("bankA", rcv2, 9*lakh), g, 7*lakh)
}
