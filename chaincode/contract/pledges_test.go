package contract

import (
	"encoding/json"
	"strings"
	"testing"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Scenario A, end to end: two banks race for one ₹9 L invoice; the loser
// then tries to pledge more of it than is left.
func TestScenarioA(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA", "bankB")
	w.consent(id, "bankB", model.ClaimFinancing, model.ClaimPledge)

	txA, oA := w.l.Simulate(w.caller("bankA", nil), Invoke, "ReserveFinancing", args(obj{"receivableId": id, "amount": ask6L}))
	txB, _ := w.l.Simulate(w.caller("bankB", nil), Invoke, "ReserveFinancing", args(obj{"receivableId": id, "amount": ask5L}))
	res, err := w.l.CommitBlock(txA, txB)
	if err != nil || res[0].Code != "" || res[1].Code != codes.MVCCReadConflict {
		t.Fatalf("race: %v %v", res, err)
	}
	var cl model.Claim
	if err := json.Unmarshal(oA.Payload, &cl); err != nil {
		t.Fatal(err)
	}
	w.claims[cl.ID], w.rcvs[id] = true, true
	w.refused(codes.InsufficientAvailable, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": ask5L})

	o := w.do("bankB", "PledgeReceivable", obj{"receivableId": id, "amount": ask5L})
	if o.Code() != codes.PledgeExceedsAvailable || !strings.Contains(o.Rejected.Detail, "available 30000000") {
		t.Fatalf("pledge: %s %v", o.Code(), o.Rejected)
	}
	w.must("bankB", "PledgeReceivable", obj{"receivableId": id, "amount": 3 * lakh})
	if r := w.receivable(id); r.Eligible.Available() != 0 {
		t.Fatalf("available %d", r.Eligible.Available())
	}
}

func TestPledgeRules(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")

	// Pledge consent is its own purpose.
	w.refused(codes.NotAuthorisedBySupplier, "bankA", "PledgeReceivable", obj{"receivableId": id, "amount": lakh})
	w.consent(id, "bankA", model.ClaimFinancing, model.ClaimPledge)
	w.refused(codes.RoleNotPermitted, "msme", "PledgeReceivable", obj{"receivableId": id, "amount": lakh})
	w.refused(codes.InvalidAmount, "bankA", "PledgeReceivable", obj{"receivableId": id, "amount": 0})

	// Facility terms are private, like loan terms.
	terms := []byte(`{"facility":"CC-limit","marginBps":2500}`)
	p := w.mustT("bankA", "PledgeReceivable", obj{"receivableId": id, "amount": 4 * lakh, "termsHash": sha256Hex(terms)},
		map[string][]byte{TransientTerms: terms})["id"].(string)
	if c := w.claim(p); c.Type != model.ClaimPledge || c.Bucket != model.BucketEligible || c.Status != model.ClaimActive || c.TermsHash != sha256Hex(terms) {
		t.Fatalf("pledge %+v", c)
	}

	// Financing and pledges share the eligible value.
	w.refused(codes.InsufficientAvailable, "bankA", "ReserveFinancing", obj{"receivableId": id, "amount": 5*lakh + 1})
	w.active("bankA", id, 5*lakh)

	// Guarantee cover backs financing only.
	g := w.issueGuarantee("bankA", 5*lakh, 7500, false)
	w.refused(codes.InvalidState, "bankA", "AttachCover", obj{"claimId": p, "guaranteeId": g, "amount": lakh})

	// The holder reduces or releases it; the value returns at once.
	w.must("bankA", "ReduceClaim", obj{"claimId": p, "amount": lakh, "reason": model.ReasonFacilityClosed})
	w.refused(codes.NotTheHolder, "bankB", "ReleaseClaim", obj{"claimId": p, "reason": model.ReasonFacilityClosed})

	// Transfer needs the supplier's pledge consent for the new holder.
	w.consent(id, "bankB", model.ClaimFinancing)
	w.refused(codes.NotAuthorisedBySupplier, "bankA", "TransferClaim", obj{"claimId": p, "to": "bankB"})
	w.consent(id, "bankB", model.ClaimPledge)
	w.must("bankA", "TransferClaim", obj{"claimId": p, "to": "bankB"})

	// Payment evidence closes pledges with everything else.
	ev := w.reportPayment(id, "bankA")
	w.must("bankA", "ConfirmPayment", obj{"evidenceId": ev})
	if c := w.claim(p); c.Status != model.ClaimSettled {
		t.Fatalf("pledge after payment %+v", c)
	}
}

func TestPledgedOnlyInvoiceIsPaidToSupplier(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice()
	w.consent(id, "bankA", model.ClaimPledge)
	p := w.must("bankA", "PledgeReceivable", obj{"receivableId": id, "amount": lakh})["id"].(string)
	w.refused(codes.PayeeNotEntitled, "buyer", "ReportPayment", w.paymentReq(id, "bankA"))
	ev := w.reportPayment(id, "msme")
	w.must("msme", "ConfirmPayment", obj{"evidenceId": ev})
	if c := w.claim(p); c.Status != model.ClaimSettled {
		t.Fatalf("pledge after payment %+v", c)
	}
}
