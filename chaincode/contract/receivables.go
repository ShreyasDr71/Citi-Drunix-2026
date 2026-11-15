package contract

import (
	"slices"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
	"capitaljaal/chaincode/rules"
)

// Receivable lifecycle (B3, B10) and supplier consent (B4, L1, L6).
//
//	REGISTERED --buyer accepts--> ACCEPTED <--buyer resolves-- DISPUTED
//	     |                           |  \--buyer disputes------^
//	     \--supplier cancels--> CANCELLED (only with nothing claimed)
//
// PAID is reached only through confirmed payment evidence (payments.go).

func init() {
	write("RegisterReceivable", registerReceivable)
	write("AcceptReceivable", acceptReceivable)
	write("DisputeReceivable", disputeReceivable)
	write("ResolveDispute", resolveDispute)
	write("CancelReceivable", cancelReceivable)
	write("GrantConsent", grantConsent)
	write("WithdrawConsent", withdrawConsent)
	query("ReadReceivable", readReceivable)
	query("ReadConsent", readConsent)
}

type RegisterReceivableReq struct {
	WSReq
	// Fingerprint is the keyed hash of the invoice's identity, computed
	// off-ledger; the invoice number and GSTIN never reach the ledger.
	Fingerprint string    `json:"fingerprint"`
	Buyer       string    `json:"buyer"`
	Amt         model.Amt `json:"amt"`
	IssueDate   string    `json:"issueDate"`
	DueDate     string    `json:"dueDate"`
	DocDigest   string    `json:"docDigest"`
	ExportDate  string    `json:"exportDate,omitempty"`
}

func registerReceivable(c *Ctx, r RegisterReceivableReq) (any, error) {
	if err := c.requireRole(model.RoleSupplier); err != nil {
		return nil, err
	}
	if err := model.ValidDigest("fingerprint", r.Fingerprint); err != nil {
		return nil, err
	}
	if err := model.ValidDigest("docDigest", r.DocDigest); err != nil {
		return nil, err
	}
	if err := r.Amt.Validate(); err != nil {
		return nil, err
	}
	issue, err := model.ParseDate("issueDate", r.IssueDate)
	if err != nil {
		return nil, err
	}
	due, err := model.ParseDate("dueDate", r.DueDate)
	if err != nil {
		return nil, err
	}
	if due.Before(issue) {
		return nil, codes.New(codes.BadRequest, "dueDate is before issueDate")
	}
	if issue.After(c.Now) {
		return nil, codes.New(codes.BadRequest, "issueDate is in the future")
	}
	if r.Buyer == c.Actor.ID {
		return nil, codes.New(codes.BadRequest, "supplier and buyer must differ")
	}
	if _, err := c.participant(r.Buyer, model.RoleBuyer); err != nil {
		return nil, err
	}

	rcv := model.Receivable{
		Fingerprint: r.Fingerprint,
		Supplier:    c.Actor.ID,
		Buyer:       r.Buyer,
		Amt:         r.Amt,
		IssueDate:   r.IssueDate,
		DueDate:     r.DueDate,
		Status:      model.RcvRegistered,
		DocDigest:   r.DocDigest,
		Eligible:    rules.Bucket{Capacity: r.Amt.Value},
	}
	if rcv.IsForeign() {
		// A foreign currency is usable only once a reference rate exists,
		// and only while that rate is current.
		if _, err := c.rate(r.Amt.Ccy); err != nil {
			if codes.CodeOf(err) == codes.RateNotAttested {
				return nil, codes.New(codes.UnsupportedCurrency, "no attested %s rate", model.RatePair(r.Amt.Ccy))
			}
			return nil, err
		}
		export, err := model.ParseDate("exportDate", r.ExportDate)
		if err != nil {
			return nil, err
		}
		if export.After(c.Now) {
			return nil, codes.New(codes.BadRequest, "exportDate is in the future")
		}
		rcv.ExportDate = r.ExportDate
		rcv.RealisationDue = model.RealisationDueDate(export)
		rcv.FXExposure = &rules.Bucket{Capacity: r.Amt.Value}
	} else if r.ExportDate != "" {
		return nil, codes.New(codes.BadRequest, "an INR invoice has no export date")
	}

	dup, err := c.exists(model.InvoiceFPKey(c.WS, r.Fingerprint))
	if err != nil {
		return nil, err
	}
	if dup {
		return nil, codes.New(codes.DuplicateInvoice, "fingerprint %s…", r.Fingerprint[:12])
	}
	id := model.NewID("RCV", c.TxID, "receivable")
	fp := model.InvoiceFingerprint{ReceivableID: id}
	if err := c.create(model.InvoiceFPKey(c.WS, r.Fingerprint), model.DocInvoiceFP, r.Fingerprint, &fp); err != nil {
		return nil, err
	}
	if err := c.create(model.ReceivableKey(c.WS, id), model.DocReceivable, id, &rcv); err != nil {
		return nil, err
	}
	c.Say("%s registered invoice %s for %s %d to %s", c.Actor.ID, id, r.Amt.Ccy, r.Amt.Value, r.Buyer)
	return rcv, nil
}

// ReceivableReq names one receivable, with an optional stale-screen check.
type ReceivableReq struct {
	WSReq
	ReceivableID    string `json:"receivableId"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

// receivable loads a receivable by ID.
func (c *Ctx) receivable(id string) (*model.Receivable, error) {
	if err := model.ValidID("receivableId", id); err != nil {
		return nil, err
	}
	var r model.Receivable
	found, err := c.get(model.ReceivableKey(c.WS, id), &r)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, codes.New(codes.NotFound, "receivable %s", id)
	}
	return &r, nil
}

// asBuyer loads a receivable that the caller must be the buyer of.
func (c *Ctx) asBuyer(r ReceivableReq) (*model.Receivable, error) {
	rcv, err := c.receivable(r.ReceivableID)
	if err != nil {
		return nil, err
	}
	if rcv.Buyer != c.Actor.ID {
		return nil, codes.New(codes.NotTheBuyer, "invoice %s", rcv.ID)
	}
	return rcv, checkVersion(&rcv.Base, r.ExpectedVersion)
}

func (c *Ctx) asSupplier(id string, expected *int64) (*model.Receivable, error) {
	rcv, err := c.receivable(id)
	if err != nil {
		return nil, err
	}
	if rcv.Supplier != c.Actor.ID {
		return nil, codes.New(codes.NotTheSupplier, "invoice %s", rcv.ID)
	}
	return rcv, checkVersion(&rcv.Base, expected)
}

func acceptReceivable(c *Ctx, r ReceivableReq) (any, error) {
	rcv, err := c.asBuyer(r)
	if err != nil {
		return nil, err
	}
	if rcv.Status != model.RcvRegistered {
		return nil, codes.New(codes.InvalidState, "invoice %s is %s", rcv.ID, rcv.Status)
	}
	if model.PastDue(rcv.DueDate, c.Now) {
		return nil, codes.New(codes.ReceivablePastDue, "due %s", rcv.DueDate)
	}
	rcv.Status, rcv.AcceptedAt = model.RcvAccepted, c.NowS
	c.Say("%s accepted invoice %s", c.Actor.ID, rcv.ID)
	return rcv, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

func disputeReceivable(c *Ctx, r ReceivableReq) (any, error) {
	rcv, err := c.asBuyer(r)
	if err != nil {
		return nil, err
	}
	if rcv.Status != model.RcvAccepted {
		return nil, codes.New(codes.InvalidState, "only an accepted invoice can be disputed; %s is %s", rcv.ID, rcv.Status)
	}
	if rcv.PendingEvidence != "" {
		return nil, codes.New(codes.SettlementPending, "invoice %s has payment evidence awaiting its payee", rcv.ID)
	}
	rcv.Status = model.RcvDisputed
	c.Say("%s disputed invoice %s; new claims are frozen", c.Actor.ID, rcv.ID)
	return rcv, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

func resolveDispute(c *Ctx, r ReceivableReq) (any, error) {
	rcv, err := c.asBuyer(r)
	if err != nil {
		return nil, err
	}
	if rcv.Status != model.RcvDisputed {
		return nil, codes.New(codes.InvalidState, "invoice %s is not disputed", rcv.ID)
	}
	rcv.Status = model.RcvAccepted
	c.Say("%s resolved the dispute on invoice %s", c.Actor.ID, rcv.ID)
	return rcv, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

func cancelReceivable(c *Ctx, r ReceivableReq) (any, error) {
	rcv, err := c.asSupplier(r.ReceivableID, r.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	if rcv.Status != model.RcvRegistered && rcv.Status != model.RcvAccepted {
		return nil, codes.New(codes.CancelNotPermitted, "invoice %s is %s", rcv.ID, rcv.Status)
	}
	if rcv.PendingEvidence != "" {
		return nil, codes.New(codes.SettlementPending, "invoice %s", rcv.ID)
	}
	if encumbered(rcv) {
		return nil, codes.New(codes.HasEncumbrances, "invoice %s", rcv.ID)
	}
	// The fingerprint stays reserved: a cancelled invoice cannot come back as
	// a fresh record with a clean history.
	rcv.Status = model.RcvCancelled
	c.Say("%s cancelled invoice %s", c.Actor.ID, rcv.ID)
	return rcv, c.update(model.ReceivableKey(c.WS, rcv.ID), rcv)
}

func encumbered(r *model.Receivable) bool {
	return r.Eligible.Claimed > 0 || r.OpenReservations > 0 || (r.FXExposure != nil && r.FXExposure.Claimed > 0)
}

func readReceivable(c *Ctx, r ReceivableReq) (any, error) { return c.receivable(r.ReceivableID) }

// ---------------------------------------------------------------------------
// Consent

type GrantConsentReq struct {
	WSReq
	ReceivableID    string            `json:"receivableId"`
	Lender          string            `json:"lender"`
	Purposes        []model.ClaimType `json:"purposes"`
	ExpiresAt       string            `json:"expiresAt"`
	ExpectedVersion *int64            `json:"expectedVersion,omitempty"`
}

// consentPurposes are the claim types a supplier can consent to; guarantee
// cover is the guarantor's to give, not the supplier's.
var consentPurposes = []model.ClaimType{model.ClaimFinancing, model.ClaimPledge, model.ClaimHedge}

func grantConsent(c *Ctx, r GrantConsentReq) (any, error) {
	rcv, err := c.asSupplier(r.ReceivableID, nil)
	if err != nil {
		return nil, err
	}
	if rcv.Status == model.RcvCancelled || rcv.Status == model.RcvPaid {
		return nil, codes.New(codes.ReceivableNotEligible, "invoice %s is %s", rcv.ID, rcv.Status)
	}
	if _, err := c.participant(r.Lender, model.RoleLender); err != nil {
		return nil, err
	}
	if len(r.Purposes) == 0 {
		return nil, codes.New(codes.BadRequest, "name at least one purpose")
	}
	var purposes []model.ClaimType
	for _, p := range r.Purposes {
		if !slices.Contains(consentPurposes, p) {
			return nil, codes.New(codes.BadRequest, "purpose %q is not one of %v", p, consentPurposes)
		}
		if p == model.ClaimHedge && !rcv.IsForeign() {
			return nil, codes.New(codes.BadRequest, "an INR invoice has no foreign-currency exposure to hedge")
		}
		if !slices.Contains(purposes, p) {
			purposes = append(purposes, p)
		}
	}
	slices.Sort(purposes)
	if _, err := model.ParseStamp("expiresAt", r.ExpiresAt); err != nil {
		return nil, err
	}
	if !model.Before(c.NowS, r.ExpiresAt) {
		return nil, codes.New(codes.BadRequest, "expiresAt must be in the future")
	}

	key := model.ConsentKey(c.WS, rcv.ID, r.Lender)
	var cns model.Consent
	found, err := c.get(key, &cns)
	if err != nil {
		return nil, err
	}
	cns.ReceivableID, cns.Lender = rcv.ID, r.Lender
	cns.Purposes, cns.ExpiresAt, cns.WithdrawnAt = purposes, r.ExpiresAt, ""
	c.Say("%s consented to %s for %v on invoice %s until %s", c.Actor.ID, r.Lender, purposes, rcv.ID, r.ExpiresAt)
	if found {
		if err := checkVersion(&cns.Base, r.ExpectedVersion); err != nil {
			return nil, err
		}
		return cns, c.update(key, &cns)
	}
	return cns, c.create(key, model.DocConsent, rcv.ID+"."+r.Lender, &cns)
}

type ConsentReq struct {
	WSReq
	ReceivableID string `json:"receivableId"`
	Lender       string `json:"lender"`
}

func withdrawConsent(c *Ctx, r ConsentReq) (any, error) {
	rcv, err := c.asSupplier(r.ReceivableID, nil)
	if err != nil {
		return nil, err
	}
	cns, err := c.consent(rcv.ID, r.Lender)
	if err != nil {
		return nil, err
	}
	if cns == nil {
		return nil, codes.New(codes.NotFound, "no consent for %s on invoice %s", r.Lender, rcv.ID)
	}
	if cns.WithdrawnAt != "" {
		return nil, codes.New(codes.InvalidState, "consent already withdrawn")
	}
	// Withdrawal stops new claims; claims already made stand.
	cns.WithdrawnAt = c.NowS
	c.Say("%s withdrew consent for %s on invoice %s", c.Actor.ID, r.Lender, rcv.ID)
	return cns, c.update(model.ConsentKey(c.WS, rcv.ID, r.Lender), cns)
}

// consent returns the consent for lender on a receivable, or nil.
func (c *Ctx) consent(receivableID, lender string) (*model.Consent, error) {
	if err := model.ValidID("lender", lender); err != nil {
		return nil, err
	}
	var cns model.Consent
	found, err := c.get(model.ConsentKey(c.WS, receivableID, lender), &cns)
	if err != nil || !found {
		return nil, err
	}
	return &cns, nil
}

// requireConsent refuses unless the supplier currently consents to lender
// for purpose on rcv.
func (c *Ctx) requireConsent(rcv *model.Receivable, lender string, purpose model.ClaimType) error {
	cns, err := c.consent(rcv.ID, lender)
	if err != nil {
		return err
	}
	if cns == nil || !cns.Allows(purpose, c.NowS) {
		return codes.New(codes.NotAuthorisedBySupplier, "%s for %s on invoice %s", lender, purpose, rcv.ID)
	}
	return nil
}

func readConsent(c *Ctx, r ConsentReq) (any, error) {
	rcv, err := c.receivable(r.ReceivableID)
	if err != nil {
		return nil, err
	}
	if c.Actor.ID != rcv.Supplier && c.Actor.ID != r.Lender {
		return nil, codes.New(codes.NotAParty, "consent on invoice %s", rcv.ID)
	}
	cns, err := c.consent(rcv.ID, r.Lender)
	if err != nil {
		return nil, err
	}
	if cns == nil {
		return nil, codes.New(codes.NotFound, "no consent for %s on invoice %s", r.Lender, rcv.ID)
	}
	return cns, nil
}
