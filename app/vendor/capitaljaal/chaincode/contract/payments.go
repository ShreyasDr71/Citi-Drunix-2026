package contract

import (
	"slices"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Payment evidence (B6, B7, L2).
//
// Capital Jaal never moves money. The buyer reports that it paid, on some
// other rail, with that rail's reference; the payee confirms or rejects.
// Confirmation releases, in one transaction, every claim on the invoice:
// financing and pledges are SETTLED, open reservations CANCELLED, guarantee
// cover SETTLED and returned to its guarantee, and the invoice is PAID.
//
//	ReportPayment (buyer) --> PENDING --ConfirmPayment (payee)--> CONFIRMED
//	                              \----RejectPayment (payee)--> REJECTED
//
// Who the payee may be: the supplier while nothing is financed; once the
// invoice is financed, only a holder of an ACTIVE financing claim, because
// the receivable has been assigned to it. A payment reference is used once,
// even if the payee rejects it. While evidence is pending, claims on the
// invoice cannot be made, reduced, released or transferred, so the payee's
// entitlement cannot change under it.
//
// Evidence covers the whole invoice. If several financiers share one
// invoice, the payee financier confirms receipt of the whole amount; how
// it is shared between them is settled off-network.

func init() {
	write("ReportPayment", reportPayment)
	write("ConfirmPayment", confirmPayment)
	write("RejectPayment", rejectPayment)
	query("ReadPaymentEvidence", readPaymentEvidence)
}

type ReportPaymentReq struct {
	WSReq
	ReceivableID string               `json:"receivableId"`
	Payee        string               `json:"payee"`
	Amt          model.Amt            `json:"amt"`
	Source       model.EvidenceSource `json:"source"`
	// RefHash is the keyed hash of the rail's reference (UTR, UETR, ...),
	// computed off-ledger.
	RefHash         string `json:"refHash"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func reportPayment(c *Ctx, r ReportPaymentReq) (any, error) {
	rcv, err := c.asBuyer(ReceivableReq{WSReq: r.WSReq, ReceivableID: r.ReceivableID, ExpectedVersion: r.ExpectedVersion})
	if err != nil {
		return nil, err
	}
	switch {
	case rcv.Status == model.RcvDisputed:
		return nil, codes.New(codes.ReceivableDisputed, "invoice %s", rcv.ID)
	case rcv.Status == model.RcvPaid:
		return nil, codes.New(codes.SettlementAlreadyApplied, "invoice %s is already paid", rcv.ID)
	case rcv.Status != model.RcvAccepted:
		return nil, codes.New(codes.ReceivableNotEligible, "invoice %s is %s", rcv.ID, rcv.Status)
	case rcv.PendingEvidence != "":
		return nil, codes.New(codes.SettlementPending, "invoice %s has evidence %s awaiting its payee", rcv.ID, rcv.PendingEvidence)
	}
	if !slices.Contains(model.EvidenceSources, r.Source) {
		return nil, codes.New(codes.BadRequest, "source must be one of %v", model.EvidenceSources)
	}
	if want := sourcesFor(rcv); !slices.Contains(want, r.Source) {
		return nil, codes.New(codes.BadRequest, "a %s invoice is paid by %v, not %s", rcv.Amt.Ccy, want, r.Source)
	}
	if err := model.ValidDigest("refHash", r.RefHash); err != nil {
		return nil, err
	}
	if err := r.Amt.Validate(); err != nil {
		return nil, err
	}
	if r.Amt.Ccy != rcv.Amt.Ccy {
		return nil, codes.New(codes.CurrencyMismatch, "invoice in %s, payment in %s", rcv.Amt.Ccy, r.Amt.Ccy)
	}
	if r.Amt.Value != rcv.Amt.Value {
		if rcv.IsForeign() {
			return nil, codes.New(codes.RealisationMismatch, "realised %s %d against an invoice of %d", r.Amt.Ccy, r.Amt.Value, rcv.Amt.Value)
		}
		return nil, codes.New(codes.InvalidAmount, "payment evidence covers the whole invoice: %d, not %d", rcv.Amt.Value, r.Amt.Value)
	}
	payee, err := c.participant(r.Payee, "")
	if err != nil {
		return nil, err
	}
	if err := c.entitled(rcv, payee.ID); err != nil {
		return nil, err
	}
	used, err := c.exists(model.PaymentRefKey(c.WS, r.RefHash))
	if err != nil {
		return nil, err
	}
	if used {
		return nil, codes.New(codes.DuplicatePaymentReference, "reference %s…", r.RefHash[:12])
	}

	id := model.NewID("EVD", c.TxID, "evidence")
	ev := model.PaymentEvidence{
		ReceivableID: rcv.ID,
		Dbtr:         c.Actor.ID,
		Cdtr:         payee.ID,
		Amt:          r.Amt,
		Source:       r.Source,
		RefHash:      r.RefHash,
		Status:       model.EvidencePending,
	}
	if err := c.create(model.EvidenceKey(c.WS, id), model.DocEvidence, id, &ev); err != nil {
		return nil, err
	}
	ref := model.PaymentRef{EvidenceID: id}
	if err := c.create(model.PaymentRefKey(c.WS, r.RefHash), model.DocPaymentRef, r.RefHash, &ref); err != nil {
		return nil, err
	}
	rcv.PendingEvidence = id
	c.Say("%s reported paying %s %d for invoice %s to %s via %s; awaiting the payee", c.Actor.ID, r.Amt.Ccy, r.Amt.Value, rcv.ID, payee.ID, r.Source)
	return ev, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

// sourcesFor is the rails a payment for rcv can arrive on: domestic rails
// for an INR invoice; for a foreign-currency one, the cross-border
// reference or the realisation certificate, which also closes its hedges.
func sourcesFor(rcv *model.Receivable) []model.EvidenceSource {
	if rcv.IsForeign() {
		return []model.EvidenceSource{model.SourceCrossBorderUETR, model.SourceExportRealisation}
	}
	return []model.EvidenceSource{model.SourceDomesticTransfer, model.SourceMandateDebit}
}

// entitled refuses a payee the invoice is not owed to.
func (c *Ctx) entitled(rcv *model.Receivable, payee string) error {
	claims, err := c.openClaims(rcv)
	if err != nil {
		return err
	}
	var financiers []string
	for _, cl := range claims {
		if cl.Type == model.ClaimFinancing && cl.Status == model.ClaimActive && !slices.Contains(financiers, cl.Holder) {
			financiers = append(financiers, cl.Holder)
		}
	}
	switch {
	case len(financiers) == 0 && payee == rcv.Supplier:
		return nil
	case len(financiers) == 0:
		return codes.New(codes.PayeeNotEntitled, "invoice %s is not financed; it is owed to its supplier", rcv.ID)
	case payee == rcv.Supplier:
		return codes.New(codes.AssignedToFinancier, "invoice %s", rcv.ID)
	case !slices.Contains(financiers, payee):
		return codes.New(codes.PayeeNotEntitled, "%s holds no financing claim on invoice %s", payee, rcv.ID)
	}
	return nil
}

// openClaims loads every claim in the invoice's open-claim index, in order.
func (c *Ctx) openClaims(rcv *model.Receivable) ([]*model.Claim, error) {
	out := make([]*model.Claim, 0, len(rcv.OpenClaims))
	for _, id := range rcv.OpenClaims {
		cl, err := c.claim(id, codes.ClaimNotFound)
		if err != nil {
			return nil, err
		}
		if !cl.Status.Open() || cl.ReceivableID != rcv.ID {
			return nil, codes.New(codes.Internal, "invoice %s indexes claim %s, which is %s", rcv.ID, id, cl.Status)
		}
		out = append(out, cl)
	}
	return out, nil
}

type EvidenceReq struct {
	WSReq
	EvidenceID string `json:"evidenceId"`
}

// pendingEvidenceFor loads payment evidence the caller must be the payee
// of, still awaiting its decision, with its invoice.
func (c *Ctx) pendingEvidenceFor(r EvidenceReq) (*model.PaymentEvidence, *model.Receivable, error) {
	ev, err := c.evidence(r.EvidenceID)
	if err != nil {
		return nil, nil, err
	}
	if ev.Cdtr != c.Actor.ID {
		return nil, nil, codes.New(codes.NotThePayee, "evidence %s", ev.ID)
	}
	if ev.Status != model.EvidencePending {
		return nil, nil, codes.New(codes.SettlementAlreadyApplied, "evidence %s is %s", ev.ID, ev.Status)
	}
	rcv, err := c.receivable(ev.ReceivableID)
	if err != nil {
		return nil, nil, err
	}
	if rcv.PendingEvidence != ev.ID {
		return nil, nil, codes.New(codes.Internal, "invoice %s is waiting on %q, not %s", rcv.ID, rcv.PendingEvidence, ev.ID)
	}
	return ev, rcv, nil
}

func (c *Ctx) evidence(id string) (*model.PaymentEvidence, error) {
	if err := model.ValidID("evidenceId", id); err != nil {
		return nil, err
	}
	var ev model.PaymentEvidence
	found, err := c.get(model.EvidenceKey(c.WS, id), &ev)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, codes.New(codes.SettlementNotFound, "%s", id)
	}
	return &ev, nil
}

// confirmPayment is the atomic release (B7): every open claim on the
// invoice, and the guarantee cover behind each, closes in this one
// transaction or not at all.
func confirmPayment(c *Ctx, r EvidenceReq) (any, error) {
	ev, rcv, err := c.pendingEvidenceFor(r)
	if err != nil {
		return nil, err
	}
	claims, err := c.openClaims(rcv)
	if err != nil {
		return nil, err
	}
	// Several covered claims may draw on one guarantee; each record is
	// written once, in first-seen order so every endorser writes alike.
	var gOrder []string
	gs := map[string]*model.Guarantee{}
	var writes []*model.Claim

	for _, cl := range claims {
		b, err := bucketOf(rcv, cl.Bucket)
		if err != nil {
			return nil, err
		}
		if err := b.Release(cl.Outstanding); err != nil {
			return nil, codes.New(codes.Internal, "bucket out of step: %v", err)
		}
		if cl.Status == model.ClaimReserved {
			cl.Status, cl.ExpiresAt = model.ClaimCancelled, ""
		} else {
			cl.Status = model.ClaimSettled
		}
		cl.Outstanding, cl.EvidenceID = 0, ev.ID
		writes = append(writes, cl)

		if cl.CoverClaimID == "" {
			continue
		}
		cov, err := c.claim(cl.CoverClaimID, codes.ClaimNotFound)
		if err != nil {
			return nil, err
		}
		g, ok := gs[cov.UnderlyingID]
		if !ok {
			if g, err = c.guarantee(cov.UnderlyingID); err != nil {
				return nil, err
			}
			gs[g.ID] = g
			gOrder = append(gOrder, g.ID)
		}
		if err := g.Cover.Release(cov.Outstanding); err != nil {
			return nil, codes.New(codes.Internal, "cover out of step: %v", err)
		}
		cov.Status, cov.Outstanding, cov.EvidenceID = model.ClaimSettled, 0, ev.ID
		writes = append(writes, cov)
	}

	for _, cl := range writes {
		ev.Closed = append(ev.Closed, cl.ID)
		if err := c.update(model.ClaimKey(c.WS, cl.ID), cl); err != nil {
			return nil, err
		}
	}
	for _, id := range gOrder {
		if err := c.update(model.GuaranteeKey(c.WS, id), gs[id]); err != nil {
			return nil, err
		}
	}
	rcv.Status, rcv.PaidAt, rcv.PendingEvidence = model.RcvPaid, c.NowS, ""
	rcv.OpenClaims, rcv.OpenReservations = nil, 0
	ev.Status, ev.ResolvedAt = model.EvidenceConfirmed, c.NowS
	if err := c.update(model.ReceivableKey(c.WS, rcv.ID), rcv); err != nil {
		return nil, err
	}
	c.Say("%s confirmed payment evidence %s; invoice %s is paid and %d claims are closed", c.Actor.ID, ev.ID, rcv.ID, len(ev.Closed))
	return ev, c.update(model.EvidenceKey(c.WS, ev.ID), ev)
}

// rejectPayment unfreezes the invoice. The reference stays used: a
// corrected report needs the rail's new reference.
func rejectPayment(c *Ctx, r EvidenceReq) (any, error) {
	ev, rcv, err := c.pendingEvidenceFor(r)
	if err != nil {
		return nil, err
	}
	rcv.PendingEvidence = ""
	ev.Status, ev.ResolvedAt = model.EvidenceRejected, c.NowS
	if err := c.update(model.ReceivableKey(c.WS, rcv.ID), rcv); err != nil {
		return nil, err
	}
	c.Say("%s rejected payment evidence %s for invoice %s", c.Actor.ID, ev.ID, rcv.ID)
	return ev, c.update(model.EvidenceKey(c.WS, ev.ID), ev)
}

// readPaymentEvidence shows evidence to its payer, its payee and the
// invoice's supplier.
func readPaymentEvidence(c *Ctx, r EvidenceReq) (any, error) {
	ev, err := c.evidence(r.EvidenceID)
	if err != nil {
		return nil, err
	}
	if c.Actor.ID == ev.Dbtr || c.Actor.ID == ev.Cdtr {
		return ev, nil
	}
	rcv, err := c.receivable(ev.ReceivableID)
	if err != nil {
		return nil, err
	}
	if rcv.Supplier != c.Actor.ID {
		return nil, codes.New(codes.NotAParty, "evidence %s", ev.ID)
	}
	return ev, nil
}
