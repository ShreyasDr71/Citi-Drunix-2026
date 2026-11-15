package contract

import (
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Collateral pledges (scenario A's second half).
//
// A lender records that a receivable is pledged as collateral for a credit
// line it has given the MSME. A pledge draws on the same eligible value as
// financing, so the same invoice can never be both sold to one bank and
// pledged to another beyond its value. Pledges are booked directly (the
// credit line already exists); they are reduced, released, transferred and
// closed by payment evidence like any other claim.
//
//	PledgeReceivable --> ACTIVE
//	    --ReduceClaim / ReleaseClaim (holder)--> smaller / RELEASED
//	    --TransferClaim (with the supplier's pledge consent for the new holder)
//	    --ConfirmPayment on the invoice--> SETTLED
//
// A pledge gives no claim to the payment itself: until the invoice is
// financed, the buyer still pays the supplier.

func init() {
	write("PledgeReceivable", pledgeReceivable)
}

type PledgeReq struct {
	WSReq
	ReceivableID string `json:"receivableId"`
	Amount       int64  `json:"amount"`
	// TermsHash, with the facility terms in the transient map, records them
	// in the bank's private collection.
	TermsHash string `json:"termsHash,omitempty"`
	// ExternalRef is an optional digest of the charge's registry filing.
	ExternalRef     string `json:"externalRef,omitempty"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func pledgeReceivable(c *Ctx, r PledgeReq) (any, error) {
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
	if err := c.requireConsent(rcv, c.Actor.ID, model.ClaimPledge); err != nil {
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
	if err := rcv.Eligible.Claim(r.Amount); err != nil {
		return nil, drawError(err, codes.PledgeExceedsAvailable, r.Amount, rcv.Eligible)
	}

	id := model.NewID("CLM", c.TxID, "pledge")
	rcv.OpenClaims = append(rcv.OpenClaims, id)
	cl := model.Claim{
		Base:         model.Base{ID: id}, // storeTerms keys the private terms by claim ID
		Type:         model.ClaimPledge,
		UnderlyingID: rcv.ID,
		Bucket:       model.BucketEligible,
		ReceivableID: rcv.ID,
		Holder:       c.Actor.ID,
		HolderMSP:    c.Actor.MSPID,
		Amt:          model.Amt{Ccy: rcv.Amt.Ccy, Value: r.Amount},
		Outstanding:  r.Amount,
		Status:       model.ClaimActive,
		ExternalRef:  r.ExternalRef,
	}
	if err := c.storeTerms(&cl, r.TermsHash); err != nil {
		return nil, err
	}
	if err := c.create(model.ClaimKey(c.WS, id), model.DocClaim, id, &cl); err != nil {
		return nil, err
	}
	c.Say("%s took a pledge of %s %d over invoice %s; %d stays available", c.Actor.ID, rcv.Amt.Ccy, r.Amount, rcv.ID, rcv.Eligible.Available())
	return cl, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}
