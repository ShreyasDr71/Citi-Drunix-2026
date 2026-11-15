package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
	"capitaljaal/chaincode/rules"
)

// Financing claims (B1, B2, B8, B9, B13).
//
//	ReserveFinancing --> RESERVED --CommitReservation--> ACTIVE
//	                        |  \--CancelReservation--> CANCELLED
//	                        \--ExpireReservation (after expiry, anyone)--> EXPIRED
//	ACTIVE --ReduceClaim--> ACTIVE (smaller) / RELEASED (to zero)
//	ACTIVE --ReleaseClaim--> RELEASED
//	ACTIVE --TransferClaim--> ACTIVE under a new holder
//	RESERVED / ACTIVE --ConfirmPayment--> CANCELLED / SETTLED (payments.go)
//
// Every move into or out of an open state draws or returns value in the
// claim's bucket in the same transaction, so a bucket's Claimed is always
// the sum of its open claims' Outstanding. The same functions reduce and
// release guarantee cover (COVER claims, guarantees.go).

func init() {
	write("ReserveFinancing", reserveFinancing)
	write("CommitReservation", commitReservation)
	write("CancelReservation", cancelReservation)
	write("ExpireReservation", expireReservation)
	write("ReduceClaim", reduceClaim)
	write("ReleaseClaim", releaseClaim)
	write("TransferClaim", transferClaim)
	write("SetClaimTerms", setClaimTerms)
	query("ReadClaim", readClaim)
	query("ReadTerms", readTerms)
	query("VerifyTerms", verifyTerms)
}

// TransientTerms is the transient-map key carrying a claim's private terms.
const TransientTerms = "terms"

type ReserveReq struct {
	WSReq
	ReceivableID    string `json:"receivableId"`
	Amount          int64  `json:"amount"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func reserveFinancing(c *Ctx, r ReserveReq) (any, error) {
	if err := c.requireRole(model.RoleLender); err != nil {
		return nil, err
	}
	rcv, err := c.receivable(r.ReceivableID)
	if err != nil {
		return nil, err
	}
	if err := checkVersion(&rcv.Base, r.ExpectedVersion); err != nil {
		return nil, err
	}
	if err := c.claimable(rcv); err != nil {
		return nil, err
	}
	if err := c.requireConsent(rcv, c.Actor.ID, model.ClaimFinancing); err != nil {
		return nil, err
	}
	if r.Amount <= 0 {
		return nil, codes.New(codes.InvalidAmount, "%d", r.Amount)
	}
	cfg, _, err := c.loadConfig()
	if err != nil {
		return nil, err
	}
	if rcv.OpenReservations >= cfg.MaxOpenReservations {
		return nil, codes.New(codes.TooManyOpenReservations, "invoice %s has %d", rcv.ID, rcv.OpenReservations)
	}
	if err := rcv.Eligible.Claim(r.Amount); err != nil {
		return nil, drawError(err, codes.InsufficientAvailable, r.Amount, rcv.Eligible)
	}
	rcv.OpenReservations++

	id := model.NewID("CLM", c.TxID, "financing")
	rcv.OpenClaims = append(rcv.OpenClaims, id)
	cl := model.Claim{
		Type:         model.ClaimFinancing,
		UnderlyingID: rcv.ID,
		Bucket:       model.BucketEligible,
		ReceivableID: rcv.ID,
		Holder:       c.Actor.ID,
		HolderMSP:    c.Actor.MSPID,
		Amt:          model.Amt{Ccy: rcv.Amt.Ccy, Value: r.Amount},
		Outstanding:  r.Amount,
		Status:       model.ClaimReserved,
		ExpiresAt:    model.Stamp(c.Now.Add(time.Duration(cfg.ReservationTTLSeconds) * time.Second)),
	}
	if err := c.create(model.ClaimKey(c.WS, id), model.DocClaim, id, &cl); err != nil {
		return nil, err
	}
	c.Say("%s reserved %s %d of invoice %s until %s", c.Actor.ID, cl.Amt.Ccy, r.Amount, rcv.ID, cl.ExpiresAt)
	return cl, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

// claimable refuses a new or converting claim on an invoice that is not
// accepted, is disputed, is past due, or has payment evidence pending (B3).
func (c *Ctx) claimable(rcv *model.Receivable) error {
	switch {
	case rcv.Status == model.RcvDisputed:
		return codes.New(codes.ReceivableDisputed, "invoice %s", rcv.ID)
	case rcv.Status != model.RcvAccepted:
		return codes.New(codes.ReceivableNotEligible, "invoice %s is %s", rcv.ID, rcv.Status)
	case model.PastDue(rcv.DueDate, c.Now):
		return codes.New(codes.ReceivablePastDue, "due %s", rcv.DueDate)
	case rcv.PendingEvidence != "":
		return codes.New(codes.SettlementPending, "invoice %s", rcv.ID)
	}
	return nil
}

// drawError turns a bucket refusal into the claim type's own code, with the
// numbers a lender needs to see.
func drawError(err error, insufficient codes.Code, amount int64, b rules.Bucket) error {
	if errors.Is(err, rules.ErrInsufficientAvailable) {
		return codes.New(insufficient, "asked %d, available %d of %d", amount, b.Available(), b.Capacity)
	}
	return err
}

// ClaimReq names one claim, with an optional stale-screen check.
type ClaimReq struct {
	WSReq
	ClaimID         string `json:"claimId"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

// claim loads a claim. notFound is the code to use if it is absent, so
// reservation functions say RESERVATION_NOT_FOUND.
func (c *Ctx) claim(id string, notFound codes.Code) (*model.Claim, error) {
	if err := model.ValidID("claimId", id); err != nil {
		return nil, err
	}
	var cl model.Claim
	found, err := c.get(model.ClaimKey(c.WS, id), &cl)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, codes.New(notFound, "%s", id)
	}
	return &cl, nil
}

// heldClaim loads a claim the caller must hold.
func (c *Ctx) heldClaim(r ClaimReq, notFound codes.Code) (*model.Claim, error) {
	cl, err := c.claim(r.ClaimID, notFound)
	if err != nil {
		return nil, err
	}
	if cl.Holder != c.Actor.ID {
		return nil, codes.New(codes.NotTheHolder, "claim %s", cl.ID)
	}
	return cl, checkVersion(&cl.Base, r.ExpectedVersion)
}

// reservation loads a claim that must still be RESERVED.
func (c *Ctx) reservation(cl *model.Claim) error {
	if cl.Status != model.ClaimReserved {
		return codes.New(codes.InvalidState, "claim %s is %s, not RESERVED", cl.ID, cl.Status)
	}
	return nil
}

type CommitReq struct {
	WSReq
	ClaimID string `json:"claimId"`
	// Amount may be less than reserved; the rest returns to the invoice.
	Amount int64 `json:"amount"`
	// TermsHash, with the terms in the transient map, records private terms.
	TermsHash       string `json:"termsHash,omitempty"`
	ExternalRef     string `json:"externalRef,omitempty"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func commitReservation(c *Ctx, r CommitReq) (any, error) {
	cl, err := c.heldClaim(ClaimReq{WSReq: r.WSReq, ClaimID: r.ClaimID, ExpectedVersion: r.ExpectedVersion}, codes.ReservationNotFound)
	if err != nil {
		return nil, err
	}
	if err := c.reservation(cl); err != nil {
		return nil, err
	}
	if !model.Before(c.NowS, cl.ExpiresAt) {
		return nil, codes.New(codes.ReservationExpired, "claim %s expired at %s", cl.ID, cl.ExpiresAt)
	}
	if r.Amount <= 0 {
		return nil, codes.New(codes.InvalidAmount, "%d", r.Amount)
	}
	if r.Amount > cl.Outstanding {
		return nil, codes.New(codes.ExceedsReservation, "asked %d, reserved %d", r.Amount, cl.Outstanding)
	}
	if r.ExternalRef != "" {
		if err := model.ValidDigest("externalRef", r.ExternalRef); err != nil {
			return nil, err
		}
	}
	rcv, err := c.receivable(cl.ReceivableID)
	if err != nil {
		return nil, err
	}
	if err := c.claimable(rcv); err != nil {
		return nil, err
	}
	if err := c.storeTerms(cl, r.TermsHash); err != nil {
		return nil, err
	}
	if unused := cl.Outstanding - r.Amount; unused > 0 {
		if err := rcv.Eligible.Release(unused); err != nil {
			return nil, codes.New(codes.Internal, "bucket out of step: %v", err)
		}
	}
	rcv.OpenReservations--
	cl.Status, cl.ExpiresAt = model.ClaimActive, ""
	cl.Amt.Value, cl.Outstanding = r.Amount, r.Amount
	cl.ExternalRef = r.ExternalRef
	c.Say("%s committed %s %d against invoice %s", c.Actor.ID, cl.Amt.Ccy, r.Amount, rcv.ID)
	if err := c.update(model.ClaimKey(c.WS, cl.ID), cl); err != nil {
		return nil, err
	}
	return cl, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

func cancelReservation(c *Ctx, r ClaimReq) (any, error) {
	cl, err := c.heldClaim(r, codes.ReservationNotFound)
	if err != nil {
		return nil, err
	}
	if cl.Status != model.ClaimReserved {
		return nil, codes.New(codes.CancelNotPermitted, "claim %s is %s; release an active claim instead", cl.ID, cl.Status)
	}
	c.Say("%s cancelled reservation %s", c.Actor.ID, cl.ID)
	return cl, c.closeReservation(cl, model.ClaimCancelled)
}

func expireReservation(c *Ctx, r ClaimReq) (any, error) {
	cl, err := c.claim(r.ClaimID, codes.ReservationNotFound)
	if err != nil {
		return nil, err
	}
	if err := c.reservation(cl); err != nil {
		return nil, err
	}
	if model.Before(c.NowS, cl.ExpiresAt) {
		return nil, codes.New(codes.ReservationNotExpired, "claim %s expires at %s", cl.ID, cl.ExpiresAt)
	}
	c.Say("%s expired reservation %s, returning %d to invoice %s", c.Actor.ID, cl.ID, cl.Outstanding, cl.ReceivableID)
	return cl, c.closeReservation(cl, model.ClaimExpired)
}

// closeReservation returns a reservation's value to its invoice.
func (c *Ctx) closeReservation(cl *model.Claim, to model.ClaimStatus) error {
	rcv, err := c.receivable(cl.ReceivableID)
	if err != nil {
		return err
	}
	if err := rcv.Eligible.Release(cl.Outstanding); err != nil {
		return codes.New(codes.Internal, "bucket out of step: %v", err)
	}
	rcv.OpenReservations--
	dropOpen(rcv, cl.ID)
	cl.Status, cl.ExpiresAt = to, ""
	if err := c.update(model.ClaimKey(c.WS, cl.ID), cl); err != nil {
		return err
	}
	return c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

type ReduceReq struct {
	WSReq
	ClaimID         string                `json:"claimId"`
	Amount          int64                 `json:"amount"`
	Reason          model.ReductionReason `json:"reason"`
	ExpectedVersion *int64                `json:"expectedVersion,omitempty"`
}

func reduceClaim(c *Ctx, r ReduceReq) (any, error) {
	cl, err := c.activeHeld(ClaimReq{WSReq: r.WSReq, ClaimID: r.ClaimID, ExpectedVersion: r.ExpectedVersion}, r.Reason)
	if err != nil {
		return nil, err
	}
	if r.Amount <= 0 {
		return nil, codes.New(codes.InvalidAmount, "%d", r.Amount)
	}
	if r.Amount > cl.Outstanding {
		return nil, codes.New(codes.ExceedsOutstanding, "asked %d, outstanding %d", r.Amount, cl.Outstanding)
	}
	if r.Amount == cl.Outstanding {
		if err := noCover(cl); err != nil {
			return nil, err
		}
	} else if err := c.coverStillFits(cl, cl.Outstanding-r.Amount); err != nil {
		return nil, err
	}
	c.Say("%s reduced claim %s by %d (%s)", c.Actor.ID, cl.ID, r.Amount, r.Reason)
	return cl, c.returnValue(cl, r.Amount, r.Reason)
}

type ReleaseReq struct {
	WSReq
	ClaimID         string                `json:"claimId"`
	Reason          model.ReductionReason `json:"reason"`
	ExpectedVersion *int64                `json:"expectedVersion,omitempty"`
}

func releaseClaim(c *Ctx, r ReleaseReq) (any, error) {
	cl, err := c.activeHeld(ClaimReq{WSReq: r.WSReq, ClaimID: r.ClaimID, ExpectedVersion: r.ExpectedVersion}, r.Reason)
	if err != nil {
		return nil, err
	}
	if err := noCover(cl); err != nil {
		return nil, err
	}
	c.Say("%s released claim %s (%s)", c.Actor.ID, cl.ID, r.Reason)
	return cl, c.returnValue(cl, cl.Outstanding, r.Reason)
}

// activeHeld loads an ACTIVE claim the caller holds, checking the reason.
// While payment evidence is pending on the invoice the claim is frozen, so
// who the payment is owed to cannot change under the payee (B6).
func (c *Ctx) activeHeld(r ClaimReq, reason model.ReductionReason) (*model.Claim, error) {
	if !slices.Contains(model.ReductionReasons, reason) {
		return nil, codes.New(codes.BadRequest, "reason must be one of %v", model.ReductionReasons)
	}
	cl, err := c.heldClaim(r, codes.ClaimNotFound)
	if err != nil {
		return nil, err
	}
	if cl.Status != model.ClaimActive {
		return nil, codes.New(codes.InvalidState, "claim %s is %s, not ACTIVE", cl.ID, cl.Status)
	}
	rcv, err := c.receivable(cl.ReceivableID)
	if err != nil {
		return nil, err
	}
	if rcv.PendingEvidence != "" {
		return nil, codes.New(codes.SettlementPending, "invoice %s", rcv.ID)
	}
	return cl, nil
}

// noCover refuses to close a financing claim that still has guarantee
// cover attached: release the cover first, or let payment evidence close
// both together.
func noCover(cl *model.Claim) error {
	if cl.CoverClaimID != "" {
		return codes.New(codes.HasEncumbrances, "claim %s has guarantee cover %s attached; release the cover first", cl.ID, cl.CoverClaimID)
	}
	return nil
}

// returnValue reduces a claim and returns the value to the bucket it draws
// on; at zero the claim is RELEASED and leaves its bucket's index.
func (c *Ctx) returnValue(cl *model.Claim, amount int64, reason model.ReductionReason) error {
	cl.Outstanding -= amount
	cl.ReductionReason = reason
	released := cl.Outstanding == 0
	if released {
		cl.Status = model.ClaimReleased
	}
	if cl.Bucket == model.BucketCover {
		return c.returnCover(cl, amount, released)
	}
	rcv, err := c.receivable(cl.ReceivableID)
	if err != nil {
		return err
	}
	b, err := bucketOf(rcv, cl.Bucket)
	if err != nil {
		return err
	}
	if err := b.Release(amount); err != nil {
		return codes.New(codes.Internal, "bucket out of step: %v", err)
	}
	if released {
		dropOpen(rcv, cl.ID)
	}
	if err := c.update(model.ClaimKey(c.WS, cl.ID), cl); err != nil {
		return err
	}
	return c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

// bucketOf returns the receivable's bucket a claim draws on.
func bucketOf(rcv *model.Receivable, kind model.BucketKind) (*rules.Bucket, error) {
	switch {
	case kind == model.BucketEligible:
		return &rcv.Eligible, nil
	case kind == model.BucketFXExposure && rcv.FXExposure != nil:
		return rcv.FXExposure, nil
	}
	return nil, codes.New(codes.Internal, "invoice %s has no %s bucket", rcv.ID, kind)
}

// dropOpen removes a claim from the invoice's open-claim index.
func dropOpen(rcv *model.Receivable, id string) {
	rcv.OpenClaims = slices.DeleteFunc(rcv.OpenClaims, func(x string) bool { return x == id })
	if len(rcv.OpenClaims) == 0 {
		rcv.OpenClaims = nil
	}
}

type TransferReq struct {
	WSReq
	ClaimID         string `json:"claimId"`
	To              string `json:"to"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func transferClaim(c *Ctx, r TransferReq) (any, error) {
	cl, err := c.heldClaim(ClaimReq{WSReq: r.WSReq, ClaimID: r.ClaimID, ExpectedVersion: r.ExpectedVersion}, codes.ClaimNotFound)
	if err != nil {
		return nil, err
	}
	if cl.Status != model.ClaimActive {
		return nil, codes.New(codes.InvalidState, "claim %s is %s, not ACTIVE", cl.ID, cl.Status)
	}
	switch cl.Type {
	case model.ClaimCover:
		return nil, codes.New(codes.InvalidState, "cover %s moves only with the financing claim it backs", cl.ID)
	case model.ClaimHedge:
		return nil, codes.New(codes.InvalidState, "hedge %s is the booking bank's own contract and is never transferred", cl.ID)
	}
	if r.To == c.Actor.ID {
		return nil, codes.New(codes.BadRequest, "claim %s is already yours", cl.ID)
	}
	to, err := c.participant(r.To, model.RoleLender)
	if err != nil {
		return nil, err
	}
	// Cover attached to the claim moves with it, in the same transaction,
	// if its guarantee allows that; otherwise the claim cannot move.
	var cover *model.Claim
	if cl.CoverClaimID != "" {
		if cover, err = c.claim(cl.CoverClaimID, codes.ClaimNotFound); err != nil {
			return nil, err
		}
		g, err := c.guarantee(cover.UnderlyingID)
		if err != nil {
			return nil, err
		}
		if !g.Transferable {
			return nil, codes.New(codes.GuaranteeNotTransferable, "claim %s is backed by guarantee %s", cl.ID, g.ID)
		}
	}
	rcv, err := c.receivable(cl.ReceivableID)
	if err != nil {
		return nil, err
	}
	if rcv.PendingEvidence != "" {
		return nil, codes.New(codes.SettlementPending, "invoice %s", rcv.ID)
	}
	// The supplier chose who may hold claims on its invoice (B4); that holds
	// for an assignee too.
	if err := c.requireConsent(rcv, to.ID, cl.Type); err != nil {
		return nil, err
	}
	from := cl.Holder
	cl.Holder, cl.HolderMSP = to.ID, to.MSPID
	// The old holder's terms stay in its own collection; the new holder
	// records its own with SetClaimTerms.
	cl.TermsHash = ""
	c.Say("%s transferred claim %s to %s", from, cl.ID, to.ID)
	if cover != nil {
		cover.Holder, cover.HolderMSP, cover.TermsHash = to.ID, to.MSPID, ""
		if err := c.update(model.ClaimKey(c.WS, cover.ID), cover); err != nil {
			return nil, err
		}
		c.Say("%s transferred claim %s, with its guarantee cover %s, to %s", from, cl.ID, cover.ID, to.ID)
	}
	return cl, c.update(model.ClaimKey(c.WS, cl.ID), cl)
}

type TermsReq struct {
	WSReq
	ClaimID         string `json:"claimId"`
	TermsHash       string `json:"termsHash"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func setClaimTerms(c *Ctx, r TermsReq) (any, error) {
	cl, err := c.heldClaim(ClaimReq{WSReq: r.WSReq, ClaimID: r.ClaimID, ExpectedVersion: r.ExpectedVersion}, codes.ClaimNotFound)
	if err != nil {
		return nil, err
	}
	if !cl.Status.Open() {
		return nil, codes.New(codes.InvalidState, "claim %s is %s", cl.ID, cl.Status)
	}
	if r.TermsHash == "" {
		return nil, codes.New(codes.BadRequest, "termsHash is required")
	}
	if err := c.storeTerms(cl, r.TermsHash); err != nil {
		return nil, err
	}
	c.Say("%s recorded private terms for claim %s", c.Actor.ID, cl.ID)
	return cl, c.update(model.ClaimKey(c.WS, cl.ID), cl)
}

// storeTerms writes the transient terms to the caller's own private
// collection and records their hash on the claim (B13). With no hash and no
// terms it does nothing; one without the other is refused.
func (c *Ctx) storeTerms(cl *model.Claim, termsHash string) error {
	tm, err := c.stub.GetTransient()
	if err != nil {
		return codes.New(codes.Internal, "transient: %v", err)
	}
	terms := tm[TransientTerms]
	if termsHash == "" && terms == nil {
		return nil
	}
	if termsHash == "" || terms == nil {
		return codes.New(codes.BadRequest, "send termsHash together with the terms in the transient map")
	}
	if err := model.ValidDigest("termsHash", termsHash); err != nil {
		return err
	}
	coll, ok := model.TermsCollection(c.Ident.MSPID)
	if !ok {
		return codes.New(codes.PrivateDataUnavailable, "%s has no terms collection", c.Ident.MSPID)
	}
	if got := sha256Hex(terms); got != termsHash {
		return codes.New(codes.TermsHashMismatch, "terms hash to %s…", got[:12])
	}
	if err := c.putPrivate(coll, model.TermsKey(c.WS, cl.ID), terms); err != nil {
		return err
	}
	cl.TermsHash = termsHash
	return nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// readClaim shows a claim to its holder, the invoice's supplier and, for
// cover, its guarantor only; other lenders see the invoice's available
// value, not who holds what (L1).
func readClaim(c *Ctx, r ClaimReq) (any, error) {
	cl, err := c.claim(r.ClaimID, codes.ClaimNotFound)
	if err != nil {
		return nil, err
	}
	if cl.Holder == c.Actor.ID {
		return cl, nil
	}
	rcv, err := c.receivable(cl.ReceivableID)
	if err != nil {
		return nil, err
	}
	if rcv.Supplier == c.Actor.ID {
		return cl, nil
	}
	if cl.Bucket == model.BucketCover {
		g, err := c.guarantee(cl.UnderlyingID)
		if err != nil {
			return nil, err
		}
		if g.Guarantor == c.Actor.ID {
			return cl, nil
		}
	}
	return nil, codes.New(codes.NotAParty, "claim %s", cl.ID)
}

// readTerms returns a claim's private terms to members of the holder's
// collection only.
func readTerms(c *Ctx, r ClaimReq) (any, error) {
	cl, err := c.claim(r.ClaimID, codes.ClaimNotFound)
	if err != nil {
		return nil, err
	}
	coll, ok := model.TermsCollection(cl.HolderMSP)
	if !ok || cl.TermsHash == "" {
		return nil, codes.New(codes.NotFound, "claim %s has no private terms", cl.ID)
	}
	b, err := c.stub.GetPrivateData(coll, model.TermsKey(c.WS, cl.ID))
	if err != nil {
		return nil, codes.New(codes.PrivateDataUnavailable, "%s is not a member of %s", c.Ident.MSPID, coll)
	}
	if b == nil {
		return nil, codes.New(codes.PrivateDataUnavailable, "terms not held on this peer")
	}
	if sha256Hex(b) != cl.TermsHash {
		return nil, codes.New(codes.TermsHashMismatch, "claim %s", cl.ID)
	}
	return rawJSON(b), nil
}

// VerifyResult says whether the private terms behind a claim match its hash.
type VerifyResult struct {
	ClaimID    string `json:"claimId"`
	Collection string `json:"collection"`
	TermsHash  string `json:"termsHash"`
	Match      bool   `json:"match"`
}

// verifyTerms is open to every org: it compares the hash the private
// collection holds with the hash on the claim, without revealing the terms.
func verifyTerms(c *Ctx, r ClaimReq) (any, error) {
	cl, err := c.claim(r.ClaimID, codes.ClaimNotFound)
	if err != nil {
		return nil, err
	}
	coll, ok := model.TermsCollection(cl.HolderMSP)
	if !ok || cl.TermsHash == "" {
		return nil, codes.New(codes.NotFound, "claim %s has no private terms", cl.ID)
	}
	h, err := c.stub.GetPrivateDataHash(coll, model.TermsKey(c.WS, cl.ID))
	if err != nil {
		return nil, codes.New(codes.Internal, "private hash: %v", err)
	}
	return VerifyResult{ClaimID: cl.ID, Collection: coll, TermsHash: cl.TermsHash, Match: hex.EncodeToString(h) == cl.TermsHash}, nil
}

// rawJSON passes already-encoded JSON through json.Marshal untouched.
type rawJSON []byte

func (r rawJSON) MarshalJSON() ([]byte, error) { return r, nil }
