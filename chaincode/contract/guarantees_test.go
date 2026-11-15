package contract

import (
	"testing"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// ---------------------------------------------------------------------------
// B5: guarantees and cover

func TestIssueGuarantee(t *testing.T) {
	w := newWorld(t)
	w.refused(codes.RoleNotPermitted, "bankA", "IssueGuarantee", w.guaranteeReq("bankA", 5*lakh, 7500, false))

	bad := w.guaranteeReq("bankA", 5*lakh, 7500, false)
	bad["msme"] = "buyer"
	w.refused(codes.WrongParticipantRole, "guarantor", "IssueGuarantee", bad)
	bad = w.guaranteeReq("msme", 5*lakh, 7500, false)
	w.refused(codes.WrongParticipantRole, "guarantor", "IssueGuarantee", bad)
	w.refused(codes.BadRequest, "guarantor", "IssueGuarantee", w.guaranteeReq("bankA", 5*lakh, 0, false))
	w.refused(codes.BadRequest, "guarantor", "IssueGuarantee", w.guaranteeReq("bankA", 5*lakh, 10_001, false))
	w.refused(codes.InvalidAmount, "guarantor", "IssueGuarantee", w.guaranteeReq("bankA", 0, 7500, false))
	bad = w.guaranteeReq("bankA", 5*lakh, 7500, false)
	bad["expiresAt"] = model.Stamp(t0)
	w.refused(codes.BadRequest, "guarantor", "IssueGuarantee", bad)

	g := w.issueGuarantee("bankA", 5*lakh, 7500, false)
	if got := w.guarantee(g); got.Cover.Capacity != 5*lakh || got.Status != model.GuaranteeActive {
		t.Fatalf("issued %+v", got)
	}

	// Need to know: guarantor, MSME and beneficiary only.
	for _, who := range []string{"guarantor", "msme", "bankA"} {
		if _, err := w.query(who, "ReadGuarantee", obj{"guaranteeId": g}); err != nil {
			t.Fatalf("%s ReadGuarantee: %v", who, err)
		}
	}
	if _, err := w.query("bankB", "ReadGuarantee", obj{"guaranteeId": g}); err == nil || err.Code != codes.NotAParty {
		t.Fatalf("bankB ReadGuarantee: %v", err)
	}
	if _, err := w.query("bankA", "ReadGuarantee", obj{"guaranteeId": "GTE-NOPE"}); err == nil || err.Code != codes.GuaranteeNotFound {
		t.Fatalf("missing guarantee: %v", err)
	}
}

func TestCoverRules(t *testing.T) {
	w := newWorld(t)
	g := w.issueGuarantee("bankA", 5*lakh, 7500, false) // ₹5 L of cover, at most 75% of a claim
	rcv := w.acceptedInvoice("bankA", "bankB")
	fin := w.active("bankA", rcv, ask6L)

	attach := func(claim, gte string, amount int64) obj {
		return obj{"claimId": claim, "guaranteeId": gte, "amount": amount}
	}
	w.refused(codes.GuaranteeNotFound, "bankA", "AttachCover", attach(fin, "GTE-NOPE", lakh))
	w.refused(codes.RoleNotPermitted, "msme", "AttachCover", attach(fin, g, lakh))

	// Only the beneficiary draws on the guarantee.
	finB := w.active("bankB", rcv, lakh)
	w.refused(codes.NotTheBeneficiary, "bankB", "AttachCover", attach(finB, g, lakh))

	// Cover backs an ACTIVE financing claim the caller holds.
	res := w.reserve("bankA", rcv, lakh)
	w.refused(codes.InvalidState, "bankA", "AttachCover", attach(res, g, lakh))
	w.must("bankA", "CancelReservation", obj{"claimId": res})
	w.refused(codes.NotTheHolder, "bankA", "AttachCover", attach(finB, g, lakh))
	w.refused(codes.InvalidAmount, "bankA", "AttachCover", attach(fin, g, 0))

	// At most 75% of ₹6 L = ₹4.5 L.
	w.refused(codes.CoverageRatioExceeded, "bankA", "AttachCover", attach(fin, g, 4*lakh+50*100_000+1))
	cov := w.attachCover("bankA", fin, g, 4*lakh+50*100_000)
	if c := w.claim(cov); c.Type != model.ClaimCover || c.CoversClaimID != fin || c.Bucket != model.BucketCover || c.UnderlyingID != g {
		t.Fatalf("cover claim %+v", c)
	}
	if w.claim(fin).CoverClaimID != cov {
		t.Fatal("financing claim does not point at its cover")
	}

	// One cover per claim.
	w.refused(codes.GuaranteeAlreadyAttached, "bankA", "AttachCover", attach(fin, g, 1))

	// The same cover can never be drawn twice: ₹0.5 L is left.
	fin2 := w.active("bankA", rcv, 2*lakh)
	w.refused(codes.GuaranteeCoverageExhausted, "bankA", "AttachCover", attach(fin2, g, lakh))
	w.attachCover("bankA", fin2, g, 50*100_000)
	if gt := w.guarantee(g); gt.Cover.Available() != 0 {
		t.Fatalf("cover left %d", gt.Cover.Available())
	}

	// The guarantor sees the cover drawn on its guarantee; a rival does not.
	if _, err := w.query("guarantor", "ReadClaim", obj{"claimId": cov}); err != nil {
		t.Fatalf("guarantor ReadClaim: %v", err)
	}
	if _, err := w.query("bankB", "ReadClaim", obj{"claimId": cov}); err == nil || err.Code != codes.NotAParty {
		t.Fatalf("bankB ReadClaim: %v", err)
	}
}

func TestCoverMustMatchMSMEAndCurrency(t *testing.T) {
	w := newWorld(t)
	g := w.issueGuarantee("bankA", 5*lakh, 7500, false)

	// Another MSME's invoice.
	w.register("msme", "msme2", "TradeMSP", model.RoleSupplier, false)
	id := w.must("msme2", "RegisterReceivable", w.invoiceReq(inv9L))["id"].(string)
	w.must("buyer", "AcceptReceivable", obj{"receivableId": id})
	w.must("msme2", "GrantConsent", obj{
		"receivableId": id, "lender": "bankA", "purposes": []string{"FINANCING"},
		"expiresAt": model.Stamp(t0.Add(24 * time.Hour)),
	})
	other := w.active("bankA", id, lakh)
	w.refused(codes.GuaranteeMSMEMismatch, "bankA", "AttachCover", obj{"claimId": other, "guaranteeId": g, "amount": lakh / 2})

	// A guarantee in dollars cannot cover a rupee claim.
	usd := w.guaranteeReq("bankA", 10_000_00, 7500, false)
	usd["amt"] = obj{"ccy": "USD", "value": 10_000_00}
	gUSD := w.must("guarantor", "IssueGuarantee", usd)["id"].(string)
	rcv := w.acceptedInvoice("bankA")
	fin := w.active("bankA", rcv, lakh)
	w.refused(codes.CurrencyMismatch, "bankA", "AttachCover", obj{"claimId": fin, "guaranteeId": gUSD, "amount": lakh / 2})
}

func TestGuaranteeNotActive(t *testing.T) {
	w := newWorld(t)
	rcv := w.acceptedInvoice("bankA")
	fin := w.active("bankA", rcv, ask6L)
	fin2 := w.active("bankA", rcv, 2*lakh)

	// Withdrawn: no new cover, existing cover stands.
	g := w.issueGuarantee("bankA", 5*lakh, 7500, false)
	cov := w.attachCover("bankA", fin, g, lakh)
	w.refused(codes.NotAParty, "ops", "WithdrawGuarantee", obj{"guaranteeId": g})
	w.must("guarantor", "WithdrawGuarantee", obj{"guaranteeId": g})
	w.refused(codes.InvalidState, "guarantor", "WithdrawGuarantee", obj{"guaranteeId": g})
	w.refused(codes.GuaranteeNotActive, "bankA", "AttachCover", obj{"claimId": fin2, "guaranteeId": g, "amount": lakh})
	if w.claim(cov).Status != model.ClaimActive {
		t.Fatal("withdrawing the guarantee undid attached cover")
	}

	// Expired.
	req := w.guaranteeReq("bankA", 5*lakh, 7500, false)
	req["expiresAt"] = model.Stamp(t0.Add(time.Hour))
	g2 := w.must("guarantor", "IssueGuarantee", req)["id"].(string)
	w.now = t0.Add(time.Hour)
	w.refused(codes.GuaranteeNotActive, "bankA", "AttachCover", obj{"claimId": fin2, "guaranteeId": g2, "amount": lakh})
}

func TestCoveredClaimChanges(t *testing.T) {
	w := newWorld(t)
	g := w.issueGuarantee("bankA", 5*lakh, 7500, false)
	rcv := w.acceptedInvoice("bankA")
	fin := w.active("bankA", rcv, ask6L)
	cov := w.attachCover("bankA", fin, g, 4*lakh+50*100_000) // exactly 75%

	// A covered claim cannot be closed on its own...
	w.refused(codes.HasEncumbrances, "bankA", "ReleaseClaim", obj{"claimId": fin, "reason": model.ReasonFacilityClosed})
	w.refused(codes.HasEncumbrances, "bankA", "ReduceClaim", obj{"claimId": fin, "amount": ask6L, "reason": model.ReasonRepaidOffNetwork})
	// ...nor shrunk below what its cover's ratio allows.
	w.refused(codes.CoverageRatioExceeded, "bankA", "ReduceClaim", obj{"claimId": fin, "amount": 1, "reason": model.ReasonPartialRepayment})

	// Reduce the cover first (holder only), then the claim.
	w.refused(codes.NotTheHolder, "bankB", "ReduceClaim", obj{"claimId": cov, "amount": lakh, "reason": model.ReasonPartialRepayment})
	w.must("bankA", "ReduceClaim", obj{"claimId": cov, "amount": lakh + 50*100_000, "reason": model.ReasonPartialRepayment})
	if gt := w.guarantee(g); gt.Cover.Claimed != 3*lakh {
		t.Fatalf("guarantee claimed %d", gt.Cover.Claimed)
	}
	w.must("bankA", "ReduceClaim", obj{"claimId": fin, "amount": 2 * lakh, "reason": model.ReasonPartialRepayment}) // 75% of 4 L = 3 L

	// Releasing the cover frees both the guarantee and the claim.
	w.must("bankA", "ReleaseClaim", obj{"claimId": cov, "reason": model.ReasonFacilityClosed})
	if gt := w.guarantee(g); gt.Cover.Claimed != 0 {
		t.Fatalf("guarantee claimed %d", gt.Cover.Claimed)
	}
	if c := w.claim(fin); c.CoverClaimID != "" {
		t.Fatalf("claim still points at cover %s", c.CoverClaimID)
	}
	w.must("bankA", "ReleaseClaim", obj{"claimId": fin, "reason": model.ReasonFacilityClosed})
	if r := w.receivable(rcv); r.Eligible.Claimed != 0 || r.OpenClaims != nil {
		t.Fatalf("invoice after release %+v", r)
	}
}

func TestCoverMovesWithTransferOnlyIfTransferable(t *testing.T) {
	w := newWorld(t)
	rcv := w.acceptedInvoice("bankA", "bankB")

	fixed := w.issueGuarantee("bankA", 5*lakh, 7500, false)
	fin := w.active("bankA", rcv, 4*lakh)
	w.attachCover("bankA", fin, fixed, 2*lakh)
	w.refused(codes.GuaranteeNotTransferable, "bankA", "TransferClaim", obj{"claimId": fin, "to": "bankB"})

	moving := w.issueGuarantee("bankA", 5*lakh, 7500, true)
	fin2 := w.active("bankA", rcv, 4*lakh)
	cov := w.attachCover("bankA", fin2, moving, 3*lakh)
	// Cover never moves on its own.
	w.refused(codes.InvalidState, "bankA", "TransferClaim", obj{"claimId": cov, "to": "bankB"})

	w.must("bankA", "TransferClaim", obj{"claimId": fin2, "to": "bankB"})
	if c := w.claim(cov); c.Holder != "bankB" || c.HolderMSP != "BankBMSP" {
		t.Fatalf("cover after transfer %+v", c)
	}
	w.refused(codes.NotTheHolder, "bankA", "ReduceClaim", obj{"claimId": cov, "amount": lakh, "reason": model.ReasonCorrection})
	w.must("bankB", "ReduceClaim", obj{"claimId": cov, "amount": lakh, "reason": model.ReasonCorrection})
}
