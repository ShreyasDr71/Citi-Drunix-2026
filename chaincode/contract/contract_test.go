package contract

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// ---------------------------------------------------------------------------
// Framework

func TestEveryFunctionIsCatalogued(t *testing.T) {
	if len(Functions()) < 20 {
		t.Fatalf("only %d functions registered", len(Functions()))
	}
	w := newWorld(t)
	w.refused(codes.UnknownFunc, "bankA", "MintToken", obj{})
	w.refused(codes.BadRequest, "bankA", "ReserveFinancing", obj{"receivableId": "x", "amount": 1, "colour": "red"})
	w.refused(codes.BadRequest, "bankA", "WhoAmI", obj{"ws": "bad~ws"})
}

func TestQueriesNeverWrite(t *testing.T) {
	w := newWorld(t)
	rcv := w.acceptedInvoice("bankA")
	h := w.l.Height()
	if _, err := w.query("bankA", "ReadReceivable", obj{"receivableId": rcv}); err != nil {
		t.Fatal(err)
	}
	me, err := w.query("bankB", "WhoAmI", obj{})
	if err != nil || me["id"] != "bankB" || me["mspId"] != "BankBMSP" {
		t.Fatalf("WhoAmI = %v, %v", me, err)
	}
	if w.l.Height() != h {
		t.Fatal("a query reached the orderer")
	}
}

// ---------------------------------------------------------------------------
// T3: identities and roles

func TestIdentityAndRoles(t *testing.T) {
	w := newWorld(t)

	// An unregistered certificate cannot act.
	w.addUser("stranger", "BankAMSP")
	w.refused(codes.UnregisteredIdentity, "stranger", "WhoAmI", obj{})
	// Nor can it take over an org that already has an administrator.
	w.refused(codes.AdminRequired, "stranger", "Bootstrap", obj{"participantId": "stranger", "role": model.RoleLender})
	// A registered certificate in another workspace is a stranger here.
	w.refused(codes.UnregisteredIdentity, "bankA", "WhoAmI", obj{"ws": "w2"})

	// Only an administrator registers, and only its own org's members.
	w.register("bankA", "bankA-ops", "BankAMSP", model.RoleLender, false)
	w.addUser("bankA-clerk", "BankAMSP")
	w.refused(codes.AdminRequired, "bankA-ops", "RegisterParticipant", obj{
		"participantId": "bankA-clerk", "role": model.RoleLender, "identityKey": identityKey(w.users["bankA-clerk"]),
	})
	w.addUser("spy", "BankBMSP")
	w.refused(codes.AdminRequired, "bankA", "RegisterParticipant", obj{
		"participantId": "spy", "role": model.RoleLender, "identityKey": identityKey(w.users["spy"]),
	})

	// A bank cannot register a buyer: roles are bound to organisations.
	w.addUser("fake-buyer", "BankAMSP")
	w.refused(codes.RoleNotPermitted, "bankA", "RegisterParticipant", obj{
		"participantId": "fake-buyer", "role": model.RoleBuyer, "identityKey": identityKey(w.users["fake-buyer"]),
	})

	// One certificate, one participant; one participant ID, one record.
	w.refused(codes.IdentityRegistered, "bankA", "RegisterParticipant", obj{
		"participantId": "bankA-again", "role": model.RoleLender, "identityKey": identityKey(w.users["bankA-ops"]),
	})
	w.refused(codes.AlreadyExists, "bankA", "RegisterParticipant", obj{
		"participantId": "bankA-ops", "role": model.RoleLender, "identityKey": identityKey(w.users["bankA-clerk"]),
	})

	// Roles gate functions.
	w.refused(codes.RoleNotPermitted, "bankA", "SetConfig", obj{"reservationTtlSeconds": 600, "maxOpenReservations": 3, "rateMaxAgeSeconds": 3600})
	w.refused(codes.RoleNotPermitted, "bankA", "RegisterReceivable", w.invoiceReq(inv9L))
	rcv := w.acceptedInvoice()
	w.refused(codes.RoleNotPermitted, "msme", "ReserveFinancing", obj{"receivableId": rcv, "amount": ask5L})
}

// ---------------------------------------------------------------------------
// B10, B3: registration and acceptance

func TestRegisterReceivable(t *testing.T) {
	w := newWorld(t)
	req := w.invoiceReq(inv9L)
	out := w.must("msme", "RegisterReceivable", req)
	if out["status"] != string(model.RcvRegistered) || out["fxExposure"] != nil {
		t.Fatalf("registered %v", out)
	}

	// B10: the same invoice, by fingerprint, is registered once.
	w.refused(codes.DuplicateInvoice, "msme", "RegisterReceivable", req)

	bad := w.invoiceReq(inv9L)
	bad["buyer"] = "nobody"
	w.refused(codes.UnknownParticipant, "msme", "RegisterReceivable", bad)
	bad["buyer"] = "bankA"
	w.refused(codes.WrongParticipantRole, "msme", "RegisterReceivable", bad)

	bad = w.invoiceReq(0)
	w.refused(codes.InvalidAmount, "msme", "RegisterReceivable", bad)

	// A foreign currency needs an attested rate first (Sprint 2 adds rates).
	usd := w.invoiceReq(50_000_00)
	usd["amt"] = obj{"ccy": "USD", "value": 50_000_00}
	usd["exportDate"] = "2026-11-02"
	w.refused(codes.UnsupportedCurrency, "msme", "RegisterReceivable", usd)
	jpy := w.invoiceReq(1)
	jpy["amt"] = obj{"ccy": "JPY", "value": 1}
	w.refused(codes.UnsupportedCurrency, "msme", "RegisterReceivable", jpy)

	bad = w.invoiceReq(inv9L)
	bad["dueDate"] = "2026-10-01"
	w.refused(codes.BadRequest, "msme", "RegisterReceivable", bad)
	bad = w.invoiceReq(inv9L)
	bad["exportDate"] = "2026-11-02"
	w.refused(codes.BadRequest, "msme", "RegisterReceivable", bad)
	bad = w.invoiceReq(inv9L)
	bad["fingerprint"] = "GSTIN-27AAAAA0000A1Z5-INV-17" // a raw identifier never reaches the ledger
	w.refused(codes.BadRequest, "msme", "RegisterReceivable", bad)
}

func TestOnlyAcceptedCurrentUndisputedInvoicesCanBeClaimed(t *testing.T) {
	w := newWorld(t)
	id := w.must("msme", "RegisterReceivable", w.invoiceReq(inv9L))["id"].(string)
	w.consent(id, "bankA", model.ClaimFinancing)

	// Not yet accepted.
	w.refused(codes.ReceivableNotEligible, "bankA", "ReserveFinancing", obj{"receivableId": id, "amount": ask5L})

	// Only the named buyer accepts.
	w.refused(codes.NotTheBuyer, "msme", "AcceptReceivable", obj{"receivableId": id})
	w.refused(codes.NotTheBuyer, "bankA", "AcceptReceivable", obj{"receivableId": id})
	w.must("buyer", "AcceptReceivable", obj{"receivableId": id})
	w.refused(codes.InvalidState, "buyer", "AcceptReceivable", obj{"receivableId": id})

	// A dispute freezes new claims; resolving it lifts the freeze.
	w.must("buyer", "DisputeReceivable", obj{"receivableId": id})
	w.refused(codes.ReceivableDisputed, "bankA", "ReserveFinancing", obj{"receivableId": id, "amount": ask5L})
	w.must("buyer", "ResolveDispute", obj{"receivableId": id})
	w.reserve("bankA", id, ask5L)

	// Past its due date, no new claims.
	w.now = time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	w.refused(codes.ReceivablePastDue, "bankA", "ReserveFinancing", obj{"receivableId": id, "amount": 1})

	// An invoice already past due cannot be accepted.
	w.now = t0
	late := w.invoiceReq(inv9L)
	late["dueDate"] = "2026-11-10"
	lid := w.must("msme", "RegisterReceivable", late)["id"].(string)
	w.refused(codes.ReceivablePastDue, "buyer", "AcceptReceivable", obj{"receivableId": lid})
}

func TestAnInvoiceIsCurrentOnItsDueDate(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")
	w.now = time.Date(2026, 12, 30, 23, 59, 59, 0, time.UTC)
	w.reserve("bankA", id, 1)
}

// ---------------------------------------------------------------------------
// B4: consent

func TestConsentGatesEveryLender(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")

	w.refused(codes.NotAuthorisedBySupplier, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": ask5L})
	w.refused(codes.NotTheSupplier, "buyer", "GrantConsent", obj{
		"receivableId": id, "lender": "bankB", "purposes": []string{"FINANCING"}, "expiresAt": "2027-01-01T00:00:00Z",
	})
	w.refused(codes.WrongParticipantRole, "msme", "GrantConsent", obj{
		"receivableId": id, "lender": "buyer", "purposes": []string{"FINANCING"}, "expiresAt": "2027-01-01T00:00:00Z",
	})
	w.refused(codes.BadRequest, "msme", "GrantConsent", obj{
		"receivableId": id, "lender": "bankB", "purposes": []string{"HEDGE"}, "expiresAt": "2027-01-01T00:00:00Z",
	})
	w.refused(codes.BadRequest, "msme", "GrantConsent", obj{
		"receivableId": id, "lender": "bankB", "purposes": []string{"COVER"}, "expiresAt": "2027-01-01T00:00:00Z",
	})

	// Consent for a pledge is not consent for financing.
	w.consent(id, "bankB", model.ClaimPledge)
	w.refused(codes.NotAuthorisedBySupplier, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": ask5L})

	// Consent expires.
	w.must("msme", "GrantConsent", obj{
		"receivableId": id, "lender": "bankB", "purposes": []string{"FINANCING"},
		"expiresAt": model.Stamp(t0.Add(time.Hour)),
	})
	w.now = t0.Add(time.Hour)
	w.refused(codes.NotAuthorisedBySupplier, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": ask5L})

	// Withdrawal stops new claims but leaves existing ones standing.
	claim := w.active("bankA", id, ask5L)
	w.must("msme", "WithdrawConsent", obj{"receivableId": id, "lender": "bankA"})
	w.refused(codes.InvalidState, "msme", "WithdrawConsent", obj{"receivableId": id, "lender": "bankA"})
	w.refused(codes.NotAuthorisedBySupplier, "bankA", "ReserveFinancing", obj{"receivableId": id, "amount": 1})
	if w.claim(claim).Status != model.ClaimActive {
		t.Fatal("withdrawing consent undid an existing claim")
	}

	// Need to know: a lender reads its own consent, not a rival's.
	if _, err := w.query("bankA", "ReadConsent", obj{"receivableId": id, "lender": "bankA"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.query("bankB", "ReadConsent", obj{"receivableId": id, "lender": "bankA"}); err == nil || err.Code != codes.NotAParty {
		t.Fatalf("rival read consent: %v", err)
	}
}

// ---------------------------------------------------------------------------
// B1, B2: double financing and the cross-org race

func TestDoubleFinancingBlocked(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA", "bankB")
	w.reserve("bankA", id, ask6L)
	w.refused(codes.InsufficientAvailable, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": ask5L})
	w.reserve("bankB", id, 3*lakh) // exactly what is left
	w.refused(codes.InsufficientAvailable, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": 1})
	w.refused(codes.InvalidAmount, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": 0})
	if r := w.receivable(id); r.Eligible.Available() != 0 {
		t.Fatalf("available %d", r.Eligible.Available())
	}
}

// Scenario A's opening: BankA and BankB reserve at the same instant. Both
// simulations pass on their own; the orderer puts BankA first; BankB's
// transaction is invalidated at commit; its retry meets the rule.
func TestCrossOrgRaceHasOneWinner(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA", "bankB")

	txA, oA := w.l.Simulate(w.caller("bankA", nil), Invoke, "ReserveFinancing", args(obj{"receivableId": id, "amount": ask6L}))
	txB, oB := w.l.Simulate(w.caller("bankB", nil), Invoke, "ReserveFinancing", args(obj{"receivableId": id, "amount": ask5L}))
	if txA == nil || txB == nil {
		t.Fatalf("both should endorse: %v / %v", oA.Rejected, oB.Rejected)
	}
	res, err := w.l.CommitBlock(txA, txB)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Code != "" || res[1].Code != codes.MVCCReadConflict {
		t.Fatalf("got %q / %q", res[0].Code, res[1].Code)
	}
	var cl model.Claim
	if err := json.Unmarshal(oA.Payload, &cl); err != nil {
		t.Fatal(err)
	}
	w.claims[cl.ID], w.rcvs[id] = true, true
	w.checkInvariant()
	if r := w.receivable(id); r.Eligible.Claimed != ask6L {
		t.Fatalf("claimed %d after race", r.Eligible.Claimed)
	}
	w.refused(codes.InsufficientAvailable, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": ask5L})
}

// ---------------------------------------------------------------------------
// B9: reservations expire and are limited

func TestReservationLifecycle(t *testing.T) {
	w := newWorld(t)
	w.must("ops", "SetConfig", obj{"reservationTtlSeconds": 600, "maxOpenReservations": 2, "rateMaxAgeSeconds": 3600})
	id := w.acceptedInvoice("bankA", "bankB")

	r1 := w.reserve("bankA", id, 2*lakh)
	r2 := w.reserve("bankB", id, 2*lakh)
	w.refused(codes.TooManyOpenReservations, "bankA", "ReserveFinancing", obj{"receivableId": id, "amount": lakh})

	// Commit: holder only, not more than reserved; the unused part returns.
	w.refused(codes.NotTheHolder, "bankB", "CommitReservation", obj{"claimId": r1, "amount": 2 * lakh})
	w.refused(codes.ExceedsReservation, "bankA", "CommitReservation", obj{"claimId": r1, "amount": 2*lakh + 1})
	w.refused(codes.ReservationNotFound, "bankA", "CommitReservation", obj{"claimId": "CLM-NOPE", "amount": 1})
	w.must("bankA", "CommitReservation", obj{"claimId": r1, "amount": lakh + 50*100_000})
	if r := w.receivable(id); r.Eligible.Claimed != 2*lakh+lakh+50*100_000 || r.OpenReservations != 1 {
		t.Fatalf("after partial commit: %+v open %d", r.Eligible, r.OpenReservations)
	}
	w.refused(codes.InvalidState, "bankA", "CommitReservation", obj{"claimId": r1, "amount": 1})
	w.refused(codes.CancelNotPermitted, "bankA", "CancelReservation", obj{"claimId": r1})

	// Not expired yet: nobody may expire it.
	w.refused(codes.ReservationNotExpired, "bankA", "ExpireReservation", obj{"claimId": r2})

	// After its lifetime it cannot be committed, and anyone may expire it.
	w.now = t0.Add(10 * time.Minute)
	w.refused(codes.ReservationExpired, "bankB", "CommitReservation", obj{"claimId": r2, "amount": 2 * lakh})
	w.must("msme", "ExpireReservation", obj{"claimId": r2})
	if c := w.claim(r2); c.Status != model.ClaimExpired {
		t.Fatalf("status %s", c.Status)
	}
	w.refused(codes.InvalidState, "msme", "ExpireReservation", obj{"claimId": r2})

	// Cancel by the holder returns the value at once.
	r3 := w.reserve("bankB", id, lakh)
	w.refused(codes.NotTheHolder, "bankA", "CancelReservation", obj{"claimId": r3})
	w.must("bankB", "CancelReservation", obj{"claimId": r3})
	if r := w.receivable(id); r.OpenReservations != 0 || r.Eligible.Claimed != lakh+50*100_000 {
		t.Fatalf("after cancel: %+v open %d", r.Eligible, r.OpenReservations)
	}
}

func TestDefaultReservationLifetime(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")
	r := w.reserve("bankA", id, lakh)
	if got, want := w.claim(r).ExpiresAt, model.Stamp(t0.Add(15*time.Minute)); got != want {
		t.Fatalf("expires %s, want %s", got, want)
	}
	w.refused(codes.BadRequest, "ops", "SetConfig", obj{"reservationTtlSeconds": 1, "maxOpenReservations": 2, "rateMaxAgeSeconds": 3600})
}

// ---------------------------------------------------------------------------
// B8: holder-only changes, reasons, transfer

func TestHolderOnlyChanges(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA", "bankB")
	cl := w.active("bankA", id, ask6L)

	w.refused(codes.NotTheHolder, "bankB", "ReduceClaim", obj{"claimId": cl, "amount": 1, "reason": model.ReasonPartialRepayment})
	w.refused(codes.NotTheHolder, "bankB", "ReleaseClaim", obj{"claimId": cl, "reason": model.ReasonPartialRepayment})
	w.refused(codes.NotTheHolder, "bankB", "TransferClaim", obj{"claimId": cl, "to": "bankB"})
	w.refused(codes.ClaimNotFound, "bankA", "ReleaseClaim", obj{"claimId": "CLM-NOPE", "reason": model.ReasonCorrection})

	// A reduction needs one of the fixed reasons; free text never reaches the ledger.
	w.refused(codes.BadRequest, "bankA", "ReduceClaim", obj{"claimId": cl, "amount": 1})
	w.refused(codes.BadRequest, "bankA", "ReduceClaim", obj{"claimId": cl, "amount": 1, "reason": "Mr Sharma paid cash"})
	w.refused(codes.ExceedsOutstanding, "bankA", "ReduceClaim", obj{"claimId": cl, "amount": ask6L + 1, "reason": model.ReasonPartialRepayment})
	w.refused(codes.InvalidAmount, "bankA", "ReduceClaim", obj{"claimId": cl, "amount": 0, "reason": model.ReasonPartialRepayment})

	w.must("bankA", "ReduceClaim", obj{"claimId": cl, "amount": lakh, "reason": model.ReasonPartialRepayment})
	if c := w.claim(cl); c.Outstanding != 5*lakh || c.Amt.Value != ask6L || c.ReductionReason != model.ReasonPartialRepayment {
		t.Fatalf("after reduce: %+v", c)
	}
	// The freed value is available to another lender at once.
	w.reserve("bankB", id, 4*lakh)

	// Reducing to zero releases the claim.
	w.must("bankA", "ReduceClaim", obj{"claimId": cl, "amount": 5 * lakh, "reason": model.ReasonRepaidOffNetwork})
	if c := w.claim(cl); c.Status != model.ClaimReleased {
		t.Fatalf("status %s", c.Status)
	}
	w.refused(codes.InvalidState, "bankA", "ReleaseClaim", obj{"claimId": cl, "reason": model.ReasonCorrection})
}

func TestReleaseReturnsValue(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")
	cl := w.active("bankA", id, inv9L)
	w.must("bankA", "ReleaseClaim", obj{"claimId": cl, "reason": model.ReasonFacilityClosed})
	if r := w.receivable(id); r.Eligible.Available() != inv9L {
		t.Fatalf("available %d", r.Eligible.Available())
	}
}

func TestTransferMovesControl(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")
	cl := w.active("bankA", id, ask6L)

	w.refused(codes.UnknownParticipant, "bankA", "TransferClaim", obj{"claimId": cl, "to": "nobody"})
	w.refused(codes.WrongParticipantRole, "bankA", "TransferClaim", obj{"claimId": cl, "to": "buyer"})
	w.refused(codes.BadRequest, "bankA", "TransferClaim", obj{"claimId": cl, "to": "bankA"})
	// The supplier has not consented to bankB holding claims on this invoice.
	w.refused(codes.NotAuthorisedBySupplier, "bankA", "TransferClaim", obj{"claimId": cl, "to": "bankB"})

	w.consent(id, "bankB", model.ClaimFinancing)
	w.must("bankA", "TransferClaim", obj{"claimId": cl, "to": "bankB"})
	c := w.claim(cl)
	if c.Holder != "bankB" || c.HolderMSP != "BankBMSP" || c.Outstanding != ask6L {
		t.Fatalf("after transfer: %+v", c)
	}
	// The old holder has lost control; the new one has it.
	w.refused(codes.NotTheHolder, "bankA", "ReleaseClaim", obj{"claimId": cl, "reason": model.ReasonCorrection})
	w.refused(codes.NotTheHolder, "bankA", "TransferClaim", obj{"claimId": cl, "to": "bankA"})
	w.must("bankB", "ReduceClaim", obj{"claimId": cl, "amount": lakh, "reason": model.ReasonPartialRepayment})

	// A reservation cannot be transferred.
	r := w.reserve("bankB", id, lakh)
	w.refused(codes.InvalidState, "bankB", "TransferClaim", obj{"claimId": r, "to": "bankA"})
}

func TestTransferBlockedWhilePaymentPending(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA", "bankB")
	cl := w.active("bankA", id, ask6L)
	// Payment evidence arrives in step 6; set the pending marker directly.
	r := w.receivable(id)
	r.PendingEvidence = "EVD-TEST"
	setRaw(t, w, model.ReceivableKey(ws, id), r)
	w.refused(codes.SettlementPending, "bankA", "TransferClaim", obj{"claimId": cl, "to": "bankB"})
	w.refused(codes.SettlementPending, "bankB", "ReserveFinancing", obj{"receivableId": id, "amount": 1})
}

// ---------------------------------------------------------------------------
// Receivable cancellation (B3)

func TestCancelReceivable(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")
	r := w.reserve("bankA", id, lakh)
	w.refused(codes.NotTheSupplier, "buyer", "CancelReceivable", obj{"receivableId": id})
	w.refused(codes.HasEncumbrances, "msme", "CancelReceivable", obj{"receivableId": id})
	w.must("bankA", "CancelReservation", obj{"claimId": r})
	w.must("msme", "CancelReceivable", obj{"receivableId": id})
	w.refused(codes.CancelNotPermitted, "msme", "CancelReceivable", obj{"receivableId": id})
	w.refused(codes.ReceivableNotEligible, "bankA", "ReserveFinancing", obj{"receivableId": id, "amount": 1})
	w.refused(codes.ReceivableNotEligible, "msme", "GrantConsent", obj{
		"receivableId": id, "lender": "bankA", "purposes": []string{"FINANCING"}, "expiresAt": "2027-01-01T00:00:00Z",
	})
}

// ---------------------------------------------------------------------------
// T2: stale screens

func TestStaleVersionRefused(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA", "bankB")
	v := w.receivable(id).Version
	w.reserve("bankB", id, lakh) // the invoice moves on
	w.refused(codes.StaleVersion, "bankA", "ReserveFinancing", obj{"receivableId": id, "amount": lakh, "expectedVersion": v})
	w.must("bankA", "ReserveFinancing", obj{"receivableId": id, "amount": lakh, "expectedVersion": v + 1})

	cl := w.active("bankA", id, lakh)
	cv := w.claim(cl).Version
	w.refused(codes.StaleVersion, "bankA", "ReduceClaim", obj{"claimId": cl, "amount": 1, "reason": model.ReasonCorrection, "expectedVersion": cv - 1})
}

// ---------------------------------------------------------------------------
// B13: private terms

func TestPrivateTerms(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA", "bankB")
	cl := w.reserve("bankA", id, ask6L)

	terms := []byte(`{"rateBps":1150,"tenorDays":45,"feeBps":25}`)
	tr := map[string][]byte{TransientTerms: terms}
	commit := obj{"claimId": cl, "amount": ask6L, "termsHash": digest("something else")}
	w.refusedT(codes.TermsHashMismatch, "bankA", "CommitReservation", commit, tr)
	w.refusedT(codes.BadRequest, "bankA", "CommitReservation", obj{"claimId": cl, "amount": ask6L}, tr)
	commit["termsHash"] = sha256Hex(terms)
	w.mustT("bankA", "CommitReservation", commit, tr)

	// The shared ledger carries the hash, never the terms.
	if c := w.claim(cl); c.TermsHash != sha256Hex(terms) {
		t.Fatalf("termsHash %q", c.TermsHash)
	}
	if bytes.Contains(w.l.Committed(model.ClaimKey(ws, cl)), []byte("rateBps")) {
		t.Fatal("terms leaked into public state")
	}
	if got := w.l.CommittedPrivate("bankATerms", model.TermsKey(ws, cl)); !bytes.Equal(got, terms) {
		t.Fatalf("private collection holds %s", got)
	}

	// BankA and the MSME's org read the terms; BankB cannot.
	for _, who := range []string{"bankA", "msme"} {
		got, err := w.query(who, "ReadTerms", obj{"claimId": cl})
		if err != nil || got["rateBps"] != float64(1150) {
			t.Fatalf("%s ReadTerms: %v %v", who, got, err)
		}
	}
	if _, err := w.query("bankB", "ReadTerms", obj{"claimId": cl}); err == nil || err.Code != codes.PrivateDataUnavailable {
		t.Fatalf("bankB ReadTerms: %v", err)
	}
	// ...but BankB can check the terms are behind the hash, without seeing them.
	v, err := w.query("bankB", "VerifyTerms", obj{"claimId": cl})
	if err != nil || v["match"] != true || v["collection"] != "bankATerms" {
		t.Fatalf("VerifyTerms: %v %v", v, err)
	}
	// BankB does not see BankA's claim at all.
	if _, err := w.query("bankB", "ReadClaim", obj{"claimId": cl}); err == nil || err.Code != codes.NotAParty {
		t.Fatalf("bankB ReadClaim: %v", err)
	}
	for _, who := range []string{"bankA", "msme"} {
		if _, err := w.query(who, "ReadClaim", obj{"claimId": cl}); err != nil {
			t.Fatalf("%s ReadClaim: %v", who, err)
		}
	}

	// The audit event names the private key, never the value.
	for _, ev := range w.l.Events() {
		if bytes.Contains(ev.Payload, []byte("rateBps")) {
			t.Fatal("terms leaked into an audit event")
		}
	}

	// After a transfer the new holder records its own terms in its own collection.
	w.must("bankA", "TransferClaim", obj{"claimId": cl, "to": "bankB"})
	if w.claim(cl).TermsHash != "" {
		t.Fatal("old holder's terms hash survived the transfer")
	}
	bTerms := []byte(`{"rateBps":1100,"tenorDays":40}`)
	w.mustT("bankB", "SetClaimTerms", obj{"claimId": cl, "termsHash": sha256Hex(bTerms)}, map[string][]byte{TransientTerms: bTerms})
	if _, err := w.query("bankA", "ReadTerms", obj{"claimId": cl}); err == nil || err.Code != codes.PrivateDataUnavailable {
		t.Fatalf("bankA read bankB's terms: %v", err)
	}
	if got := w.l.CommittedPrivate("bankBTerms", model.TermsKey(ws, cl)); !bytes.Equal(got, bTerms) {
		t.Fatalf("bankB collection holds %s", got)
	}
}

func TestTermsMustBeJSON(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")
	cl := w.reserve("bankA", id, lakh)
	bad := []byte("rate=11.5%")
	w.refusedT(codes.BadRequest, "bankA", "CommitReservation",
		obj{"claimId": cl, "amount": lakh, "termsHash": sha256Hex(bad)}, map[string][]byte{TransientTerms: bad})
}

// ---------------------------------------------------------------------------
// B15: the audit trail

func TestAuditTrailIsComplete(t *testing.T) {
	w := newWorld(t)
	id := w.acceptedInvoice("bankA")
	w.active("bankA", id, lakh)
	// afterCommit already checked each event against the ledger; here check
	// that the trail reads as a story and carries no raw identifiers.
	var fns []string
	for _, ev := range w.l.Events() {
		var ae model.AuditEvent
		if err := json.Unmarshal(ev.Payload, &ae); err != nil {
			t.Fatal(err)
		}
		fns = append(fns, ae.Fn)
		if ae.Summary == "" || ae.At == "" {
			t.Fatalf("thin audit event %+v", ae)
		}
	}
	want := "Bootstrap Bootstrap Bootstrap Bootstrap RegisterParticipant RegisterReceivable AcceptReceivable GrantConsent ReserveFinancing CommitReservation"
	if got := strings.Join(fns, " "); got != want {
		t.Fatalf("trail:\n got %s\nwant %s", got, want)
	}
}

// setRaw overwrites a committed record directly, for states later steps
// will reach through their own functions.
func setRaw(t *testing.T, w *world, key string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	tx := w.l.NewTx(w.caller("ops", nil), "test")
	if err := tx.PutState(key, b); err != nil {
		t.Fatal(err)
	}
	if _, err := w.l.Commit(tx); err != nil {
		t.Fatal(err)
	}
}
