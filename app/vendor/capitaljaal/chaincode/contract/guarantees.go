package contract

import (
	"math/big"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Guarantees and guarantee cover (B5).
//
// A guarantor issues a guarantee for one MSME, payable to one beneficiary
// lender, with a cover amount, a maximum cover ratio per claim and an
// expiry. The beneficiary attaches cover to one of its ACTIVE financing
// claims on that MSME's invoices: a COVER claim drawing on the guarantee's
// Cover bucket, so the same cover can never be drawn twice.
//
//	IssueGuarantee --> ACTIVE --WithdrawGuarantee--> WITHDRAWN (no new cover)
//	AttachCover --> COVER claim ACTIVE
//	    --ReduceClaim / ReleaseClaim (holder)--> smaller / RELEASED
//	    --ConfirmPayment on the invoice--> SETTLED, with its financing claim
//	    --TransferClaim of the financing claim--> moves with it, if transferable
//
// One financing claim has at most one cover, and the cover never exceeds
// the guarantee's ratio of what the claim still has outstanding.

func init() {
	write("IssueGuarantee", issueGuarantee)
	write("WithdrawGuarantee", withdrawGuarantee)
	write("AttachCover", attachCover)
	query("ReadGuarantee", readGuarantee)
}

// bpsWhole is 100% in basis points.
const bpsWhole = 10_000

type IssueGuaranteeReq struct {
	WSReq
	MSME        string    `json:"msme"`
	Beneficiary string    `json:"beneficiary"`
	Amt         model.Amt `json:"amt"`
	MaxRatioBps int64     `json:"maxRatioBps"`
	ExpiresAt   string    `json:"expiresAt"`
	// Transferable lets cover move with a financing claim sold to another
	// lender.
	Transferable bool `json:"transferable"`
}

func issueGuarantee(c *Ctx, r IssueGuaranteeReq) (any, error) {
	if err := c.requireRole(model.RoleGuarantor); err != nil {
		return nil, err
	}
	if _, err := c.participant(r.MSME, model.RoleSupplier); err != nil {
		return nil, err
	}
	if _, err := c.participant(r.Beneficiary, model.RoleLender); err != nil {
		return nil, err
	}
	if err := r.Amt.Validate(); err != nil {
		return nil, err
	}
	if r.MaxRatioBps < 1 || r.MaxRatioBps > bpsWhole {
		return nil, codes.New(codes.BadRequest, "maxRatioBps must be 1-%d", bpsWhole)
	}
	if _, err := model.ParseStamp("expiresAt", r.ExpiresAt); err != nil {
		return nil, err
	}
	if !model.Before(c.NowS, r.ExpiresAt) {
		return nil, codes.New(codes.BadRequest, "expiresAt must be in the future")
	}
	id := model.NewID("GTE", c.TxID, "guarantee")
	g := model.Guarantee{
		Guarantor:    c.Actor.ID,
		MSME:         r.MSME,
		Beneficiary:  r.Beneficiary,
		Ccy:          r.Amt.Ccy,
		MaxRatioBps:  r.MaxRatioBps,
		ExpiresAt:    r.ExpiresAt,
		Transferable: r.Transferable,
		Status:       model.GuaranteeActive,
	}
	g.Cover.Capacity = r.Amt.Value
	if err := c.create(model.GuaranteeKey(c.WS, id), model.DocGuarantee, id, &g); err != nil {
		return nil, err
	}
	c.Say("%s issued guarantee %s for %s, %s %d to %s, up to %d bps per claim, until %s",
		c.Actor.ID, id, r.MSME, r.Amt.Ccy, r.Amt.Value, r.Beneficiary, r.MaxRatioBps, r.ExpiresAt)
	return g, nil
}

// guarantee loads a guarantee by ID.
func (c *Ctx) guarantee(id string) (*model.Guarantee, error) {
	if err := model.ValidID("guaranteeId", id); err != nil {
		return nil, err
	}
	var g model.Guarantee
	found, err := c.get(model.GuaranteeKey(c.WS, id), &g)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, codes.New(codes.GuaranteeNotFound, "%s", id)
	}
	return &g, nil
}

type GuaranteeReq struct {
	WSReq
	GuaranteeID     string `json:"guaranteeId"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

// withdrawGuarantee stops new cover. Cover already attached stands, as a
// guarantee already given is the guarantor's obligation.
func withdrawGuarantee(c *Ctx, r GuaranteeReq) (any, error) {
	g, err := c.guarantee(r.GuaranteeID)
	if err != nil {
		return nil, err
	}
	if g.Guarantor != c.Actor.ID {
		return nil, codes.New(codes.NotAParty, "guarantee %s", g.ID)
	}
	if err := checkVersion(&g.Base, r.ExpectedVersion); err != nil {
		return nil, err
	}
	if g.Status != model.GuaranteeActive {
		return nil, codes.New(codes.InvalidState, "guarantee %s is %s", g.ID, g.Status)
	}
	g.Status = model.GuaranteeWithdrawn
	c.Say("%s withdrew guarantee %s; %d of cover stays attached", c.Actor.ID, g.ID, g.Cover.Claimed)
	return g, c.update(model.GuaranteeKey(c.WS, g.ID), g)
}

type AttachCoverReq struct {
	WSReq
	ClaimID     string `json:"claimId"`
	GuaranteeID string `json:"guaranteeId"`
	Amount      int64  `json:"amount"`
	// ExpectedVersion is the financing claim's.
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func attachCover(c *Ctx, r AttachCoverReq) (any, error) {
	if err := c.requireRole(model.RoleLender); err != nil {
		return nil, err
	}
	g, err := c.guarantee(r.GuaranteeID)
	if err != nil {
		return nil, err
	}
	if g.Beneficiary != c.Actor.ID {
		return nil, codes.New(codes.NotTheBeneficiary, "guarantee %s", g.ID)
	}
	if g.Status != model.GuaranteeActive || !model.Before(c.NowS, g.ExpiresAt) {
		return nil, codes.New(codes.GuaranteeNotActive, "guarantee %s is %s, expires %s", g.ID, g.Status, g.ExpiresAt)
	}
	fin, err := c.heldClaim(ClaimReq{WSReq: r.WSReq, ClaimID: r.ClaimID, ExpectedVersion: r.ExpectedVersion}, codes.ClaimNotFound)
	if err != nil {
		return nil, err
	}
	if fin.Type != model.ClaimFinancing || fin.Status != model.ClaimActive {
		return nil, codes.New(codes.InvalidState, "cover backs an ACTIVE financing claim; %s is a %s %s", fin.ID, fin.Status, fin.Type)
	}
	if fin.CoverClaimID != "" {
		return nil, codes.New(codes.GuaranteeAlreadyAttached, "claim %s has cover %s", fin.ID, fin.CoverClaimID)
	}
	rcv, err := c.receivable(fin.ReceivableID)
	if err != nil {
		return nil, err
	}
	if rcv.Supplier != g.MSME {
		return nil, codes.New(codes.GuaranteeMSMEMismatch, "guarantee %s is for %s, invoice %s is %s's", g.ID, g.MSME, rcv.ID, rcv.Supplier)
	}
	if err := c.claimable(rcv); err != nil {
		return nil, err
	}
	if fin.Amt.Ccy != g.Ccy {
		return nil, codes.New(codes.CurrencyMismatch, "guarantee in %s, claim in %s", g.Ccy, fin.Amt.Ccy)
	}
	if r.Amount <= 0 {
		return nil, codes.New(codes.InvalidAmount, "%d", r.Amount)
	}
	if !withinRatio(r.Amount, fin.Outstanding, g.MaxRatioBps) {
		return nil, codes.New(codes.CoverageRatioExceeded, "asked %d against %d outstanding; at most %d bps", r.Amount, fin.Outstanding, g.MaxRatioBps)
	}
	if err := g.Cover.Claim(r.Amount); err != nil {
		return nil, drawError(err, codes.GuaranteeCoverageExhausted, r.Amount, g.Cover)
	}

	id := model.NewID("CLM", c.TxID, "cover")
	cov := model.Claim{
		Type:          model.ClaimCover,
		UnderlyingID:  g.ID,
		Bucket:        model.BucketCover,
		ReceivableID:  rcv.ID,
		Holder:        c.Actor.ID,
		HolderMSP:     c.Actor.MSPID,
		Amt:           model.Amt{Ccy: g.Ccy, Value: r.Amount},
		Outstanding:   r.Amount,
		Status:        model.ClaimActive,
		CoversClaimID: fin.ID,
	}
	fin.CoverClaimID = id
	if err := c.create(model.ClaimKey(c.WS, id), model.DocClaim, id, &cov); err != nil {
		return nil, err
	}
	if err := c.update(model.ClaimKey(c.WS, fin.ID), fin); err != nil {
		return nil, err
	}
	c.Say("%s attached %s %d of guarantee %s to claim %s", c.Actor.ID, g.Ccy, r.Amount, g.ID, fin.ID)
	return cov, c.update(model.GuaranteeKey(c.WS, g.ID), g)
}

// withinRatio reports whether cover <= claim x bps / 10,000, exactly.
func withinRatio(cover, claim, bps int64) bool {
	lhs := new(big.Int).Mul(big.NewInt(cover), big.NewInt(bpsWhole))
	rhs := new(big.Int).Mul(big.NewInt(claim), big.NewInt(bps))
	return lhs.Cmp(rhs) <= 0
}

// coverStillFits refuses to shrink a covered financing claim below what
// its cover's ratio allows: reduce the cover first.
func (c *Ctx) coverStillFits(fin *model.Claim, newOutstanding int64) error {
	if fin.CoverClaimID == "" {
		return nil
	}
	cov, err := c.claim(fin.CoverClaimID, codes.ClaimNotFound)
	if err != nil {
		return err
	}
	g, err := c.guarantee(cov.UnderlyingID)
	if err != nil {
		return err
	}
	if !withinRatio(cov.Outstanding, newOutstanding, g.MaxRatioBps) {
		return codes.New(codes.CoverageRatioExceeded, "cover %s of %d would exceed %d bps of %d; reduce the cover first",
			cov.ID, cov.Outstanding, g.MaxRatioBps, newOutstanding)
	}
	return nil
}

// returnCover returns value from a COVER claim to its guarantee; once
// released, the financing claim it backed is free of it.
func (c *Ctx) returnCover(cov *model.Claim, amount int64, released bool) error {
	g, err := c.guarantee(cov.UnderlyingID)
	if err != nil {
		return err
	}
	if err := g.Cover.Release(amount); err != nil {
		return codes.New(codes.Internal, "cover out of step: %v", err)
	}
	if released {
		fin, err := c.claim(cov.CoversClaimID, codes.ClaimNotFound)
		if err != nil {
			return err
		}
		fin.CoverClaimID = ""
		if err := c.update(model.ClaimKey(c.WS, fin.ID), fin); err != nil {
			return err
		}
	}
	if err := c.update(model.ClaimKey(c.WS, cov.ID), cov); err != nil {
		return err
	}
	return c.update(model.GuaranteeKey(c.WS, g.ID), g)
}

// readGuarantee shows a guarantee to its guarantor, MSME and beneficiary.
func readGuarantee(c *Ctx, r GuaranteeReq) (any, error) {
	g, err := c.guarantee(r.GuaranteeID)
	if err != nil {
		return nil, err
	}
	switch c.Actor.ID {
	case g.Guarantor, g.MSME, g.Beneficiary:
		return g, nil
	}
	return nil, codes.New(codes.NotAParty, "guarantee %s", g.ID)
}
