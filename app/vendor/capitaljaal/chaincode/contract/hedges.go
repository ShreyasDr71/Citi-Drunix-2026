package contract

import (
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// FX hedges against a foreign-currency invoice (D7, L5).
//
// An authorised-dealer bank records a forward contract it has booked
// against the invoice's foreign-currency exposure. Hedges across every bank
// draw on one FXExposure bucket, so the exposure can never be hedged twice:
// the customer's undertaking that it is not hedged elsewhere becomes
// checkable rather than taken on trust. Capital Jaal never quotes or deals
// FX; the dealt forward rate is the bank's private terms, and the claim
// carries only the attested reference rate it was valued at.
//
//	BookHedge --> ACTIVE
//	    --ReduceClaim (partial close) / ReleaseClaim (cancelled forward)--> smaller / RELEASED
//	    --ConfirmPayment of the export proceeds--> SETTLED
//
// A hedge is the booking bank's own contract with the exporter, so it is
// never transferred.

func init() {
	write("BookHedge", bookHedge)
	query("ReadHedge", readHedge)
}

type BookHedgeReq struct {
	WSReq
	ReceivableID string `json:"receivableId"`
	// Amount is in the invoice's currency, minor units.
	Amount int64 `json:"amount"`
	// TermsHash, with the dealt terms in the transient map, records them
	// in the bank's private collection.
	TermsHash       string `json:"termsHash,omitempty"`
	ExternalRef     string `json:"externalRef,omitempty"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func bookHedge(c *Ctx, r BookHedgeReq) (any, error) {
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
	if !rcv.IsForeign() || rcv.FXExposure == nil {
		return nil, codes.New(codes.CurrencyMismatch, "invoice %s is in %s; it has no foreign-currency exposure to hedge", rcv.ID, rcv.Amt.Ccy)
	}
	if err := c.claimable(rcv); err != nil {
		return nil, err
	}
	if err := c.requireConsent(rcv, c.Actor.ID, model.ClaimHedge); err != nil {
		return nil, err
	}
	if r.Amount <= 0 {
		return nil, codes.New(codes.InvalidAmount, "%d", r.Amount)
	}
	if r.ExternalRef != "" {
		if err := model.ValidDigest("externalRef", r.ExternalRef); err != nil {
			return nil, err
		}
	}
	fx, err := c.rate(rcv.Amt.Ccy)
	if err != nil {
		return nil, err
	}
	if err := rcv.FXExposure.Claim(r.Amount); err != nil {
		return nil, drawError(err, codes.HedgeExceedsExposure, r.Amount, *rcv.FXExposure)
	}

	id := model.NewID("CLM", c.TxID, "hedge")
	rcv.OpenClaims = append(rcv.OpenClaims, id)
	cl := model.Claim{
		Type:          model.ClaimHedge,
		UnderlyingID:  rcv.ID,
		Bucket:        model.BucketFXExposure,
		ReceivableID:  rcv.ID,
		Holder:        c.Actor.ID,
		HolderMSP:     c.Actor.MSPID,
		Amt:           model.Amt{Ccy: rcv.Amt.Ccy, Value: r.Amount},
		Outstanding:   r.Amount,
		Status:        model.ClaimActive,
		ExternalRef:   r.ExternalRef,
		RefRateMicros: fx.RateMicros,
		RefRateAsOf:   fx.AsOf,
	}
	cl.ID = id // storeTerms keys the private terms by claim ID
	if err := c.storeTerms(&cl, r.TermsHash); err != nil {
		return nil, err
	}
	if err := c.create(model.ClaimKey(c.WS, id), model.DocClaim, id, &cl); err != nil {
		return nil, err
	}
	c.Say("%s booked a hedge of %s %d against invoice %s; %d of the exposure stays open",
		c.Actor.ID, rcv.Amt.Ccy, r.Amount, rcv.ID, rcv.FXExposure.Available())
	return cl, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

// readHedge is ReadClaim for hedges, refusing anything that is not one.
func readHedge(c *Ctx, r ClaimReq) (any, error) {
	cl, err := c.claim(r.ClaimID, codes.HedgeNotFound)
	if err != nil {
		return nil, err
	}
	if cl.Type != model.ClaimHedge {
		return nil, codes.New(codes.HedgeNotFound, "%s is a %s claim", cl.ID, cl.Type)
	}
	return readClaim(c, r)
}
