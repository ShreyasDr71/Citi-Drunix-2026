package api

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"capitaljaal/app/internal/cast"
	"capitaljaal/app/internal/explain"
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// ---------------------------------------------------------------------------
// AI explanations (advisory, off the decision path)
//
// The facts given to the model are built here from the viewer's own
// need-to-know view, with the same filters as snapshotFor: a lender's facts
// never include another lender's claims, names or consents, only the total
// "not shown to you" that its screen already draws as a hatched bar. Names
// are the cast's short names; GSTINs, LEIs and documents are never included.

func (s *Server) aiStatus(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.AI == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "model": s.cfg.AI.Model()})
}

// refusalBody names a refused write: what the caller sent, and the code it
// got back. No free text from the client reaches the model.
type refusalBody struct {
	Fn           string `json:"fn"`
	Code         string `json:"code"`
	ReceivableID string `json:"receivableId"`
	ClaimID      string `json:"claimId"`
	Amount       int64  `json:"amount"`
}

func (s *Server) explainRefusal(w http.ResponseWriter, r *http.Request) {
	if !s.aiOn(w) {
		return
	}
	ws, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	var b refusalBody
	if err := readJSON(r, &b); err != nil || b.Amount < 0 || b.Amount > 1e15 {
		fail(w, http.StatusBadRequest, string(codes.BadRequest), "send fn, code and the request's receivableId, claimId and amount")
		return
	}
	// Explain only a refusal this participant really got.
	found := false
	for _, x := range s.off.Rejections(ws, 200) {
		if x.Actor == v.ID && x.Fn == b.Fn && x.Code == b.Code {
			found = true
			break
		}
	}
	if !found {
		fail(w, http.StatusNotFound, "REFUSAL_NOT_FOUND", "no refused "+b.Fn+" with code "+b.Code+" by "+v.Short+" in this workspace")
		return
	}
	s.runExplain(w, r, explain.Refusal, refusalFacts(s, v, b))
}

func (s *Server) explainSummary(w http.ResponseWriter, r *http.Request) {
	if !s.aiOn(w) {
		return
	}
	_, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	s.runExplain(w, r, explain.Portfolio, portfolioFacts(s, v))
}

func (s *Server) aiOn(w http.ResponseWriter) bool {
	if s.cfg.AI == nil {
		fail(w, http.StatusServiceUnavailable, "AI_OFF", "AI explanations are not configured on this server")
		return false
	}
	return true
}

func (s *Server) runExplain(w http.ResponseWriter, r *http.Request, kind explain.Kind, f *explain.Facts) {
	addr := "" // the operator, on the loopback port, has no hourly limit
	if r.Header.Get("X-Forwarded-For") != "" {
		addr = clientAddr(r)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	res, err := s.cfg.AI.Explain(ctx, kind, f, addr)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, res)
	case errors.Is(err, explain.ErrLimit):
		fail(w, http.StatusTooManyRequests, "AI_LIMIT", "the explanation limit is reached; try again later")
	case errors.Is(err, explain.ErrUnchecked):
		fail(w, http.StatusUnprocessableEntity, "AI_UNCHECKED", "the explanation stated figures the ledger does not show, so it is not shown")
	default:
		logf("explain %s: %v", kind, err)
		fail(w, http.StatusBadGateway, "AI_FAILED", "could not write an explanation: "+err.Error())
	}
}

// ---------------------------------------------------------------------------
// facts

var roleWords = map[model.Role]string{
	model.RoleSupplier: "MSME supplier", model.RoleBuyer: "buyer", model.RoleLender: "lender",
	model.RoleGuarantor: "guarantor", model.RoleRatePublisher: "rate publisher", model.RoleOperator: "network operator",
}

var fnWords = map[string]string{
	"ReserveFinancing": "reserve financing", "CommitReservation": "fund a reservation", "CancelReservation": "cancel a reservation",
	"PledgeReceivable": "take a charge (hypothecation)", "BookHedge": "book an FX hedge", "AttachCover": "attach guarantee cover",
	"ReduceClaim": "reduce a claim", "ReleaseClaim": "release a claim", "GrantConsent": "give a lender consent",
	"WithdrawConsent": "withdraw a consent", "AcceptReceivable": "accept an invoice", "DisputeReceivable": "dispute an invoice",
	"ResolveDispute": "resolve a dispute", "ReportPayment": "report a payment", "ConfirmPayment": "confirm a payment",
	"RejectPayment": "reject payment evidence", "RegisterReceivable": "register an invoice", "CancelReceivable": "cancel an invoice",
}

var claimWords = map[model.ClaimType]string{
	model.ClaimFinancing: "financing", model.ClaimPledge: "hypothecation", model.ClaimHedge: "FX hedge", model.ClaimCover: "guarantee cover",
}

// nameFor is how a participant is named to the viewer: never another lender.
func nameFor(v viewer, id string) string {
	if id == v.ID {
		return "you"
	}
	if v.otherLender(id) {
		return "another lender"
	}
	if m, ok := cast.Get(id); ok {
		return m.Short
	}
	return id
}

func header(f *explain.Facts, v viewer) {
	f.Line("Participant: %s, %s, in the %s organisation.", v.Short, roleWords[v.Role], v.Org)
	// No block number: the facts then stay the same while nothing they
	// mention changes, so an identical question is answered from the cache.
	f.Line("Today: %s.", day(0))
}

func refusalFacts(s *Server, v viewer, b refusalBody) *explain.Facts {
	f := &explain.Facts{}
	header(f, v)
	rcvID := b.ReceivableID
	if rcvID == "" && b.ClaimID != "" {
		for _, c := range v.w.Claims {
			if c.ID == b.ClaimID && v.seesClaim(c) {
				rcvID = c.ReceivableID
			}
		}
	}
	var rcv *model.Receivable
	for i := range v.w.Receivables {
		if v.w.Receivables[i].ID == rcvID && v.seesReceivable(v.w.Receivables[i]) {
			rcv = &v.w.Receivables[i]
		}
	}
	what := fnWords[b.Fn]
	if what == "" {
		what = b.Fn
	}
	ccy := model.INR
	if rcv != nil {
		ccy = rcv.Amt.Ccy
	}
	attempt := "You tried to " + what
	if b.Amount > 0 {
		attempt += " of " + f.M(b.Amount, ccy)
	}
	if rcv != nil {
		attempt += " on invoice " + s.invoiceLabel(v, *rcv)
	}
	f.Line("%s.", attempt)
	reason := ""
	if info, ok := codes.Lookup(codes.Code(b.Code)); ok {
		reason = ": " + info.Reason
	}
	f.Line("The network refused it with code %s%s", b.Code, reason)
	if rcv == nil {
		f.Line("No invoice details are available to you for this attempt.")
		return f
	}
	f.Line("Figures as the ledger stands now:")
	s.invoiceFacts(f, v, *rcv)
	bucket := rcv.Eligible
	if b.Fn == "BookHedge" && rcv.FXExposure != nil {
		bucket = *rcv.FXExposure
	}
	if avail := bucket.Available(); b.Amount > avail && avail >= 0 {
		f.Line("Your request was larger than what is available by %s. The most that can be claimed now is %s.",
			f.M(b.Amount-avail, ccy), f.M(avail, ccy))
		if rate, ok := refRate(v, ccy); ok {
			f.Line("At the reference rate, the excess is about %s and what is available is about %s (indicative).",
				f.M(toINR(b.Amount-avail, rate.RateMicros), model.INR), f.M(toINR(avail, rate.RateMicros), model.INR))
		}
	}
	return f
}

// refRate is the network's attested reference rate for ccy, if it is fresh.
// It is the public rate every organisation holds, never a bank's dealt
// forward rate, which is private terms. A stale rate gives no conversion
// rather than a misleading one.
func refRate(v viewer, ccy string) (model.RateFix, bool) {
	maxAge := int64(24 * 60 * 60)
	if v.w.Config != nil && v.w.Config.RateMaxAgeSeconds > 0 {
		maxAge = v.w.Config.RateMaxAgeSeconds
	}
	var best model.RateFix
	for _, r := range v.w.Rates {
		if r.Pair == ccy+"/INR" && r.AsOf > best.AsOf {
			best = r
		}
	}
	at, err := time.Parse(time.RFC3339, best.AsOf)
	if err != nil || best.RateMicros <= 0 || time.Since(at) > time.Duration(maxAge)*time.Second {
		return model.RateFix{}, false
	}
	return best, true
}

// toINR converts minor units of a foreign currency to paise at a rate in
// micros, rounded to the nearest ₹1,000: an indicative figure, not a price.
func toINR(minor, rateMicros int64) int64 {
	const step = 1000 * 100 // ₹1,000 in paise
	p := new(big.Int).Mul(big.NewInt(minor), big.NewInt(rateMicros))
	p.Quo(p, big.NewInt(1_000_000))
	p.Add(p, big.NewInt(step/2))
	p.Quo(p, big.NewInt(step))
	return p.Int64() * step
}

// fxFacts gives a foreign-currency invoice's rupee equivalents, computed
// here at the attested reference rate so the model never converts.
func fxFacts(f *explain.Facts, v viewer, r model.Receivable) {
	ccy := r.Amt.Ccy
	rate, ok := refRate(v, ccy)
	if !ok {
		f.Line("  No current attested %s/INR reference rate, so no rupee equivalents are given.", ccy)
		return
	}
	line := "  Reference rate " + f.M(rate.RateMicros/10_000, model.INR) + " per " + f.M(100, ccy) +
		", attested by the network's rate desk on " + dateOf(rate.AsOf) + ". At that rate, indicatively: invoice about " +
		f.M(toINR(r.Amt.Value, rate.RateMicros), model.INR)
	if r.FXExposure != nil {
		line += "; hedged about " + f.M(toINR(r.FXExposure.Claimed, rate.RateMicros), model.INR) +
			"; unhedged about " + f.M(toINR(r.FXExposure.Available(), rate.RateMicros), model.INR)
	}
	f.Line("%s. This is the public reference rate, not any bank's hedge price.", line)
}

func portfolioFacts(s *Server, v viewer) *explain.Facts {
	f := &explain.Facts{}
	header(f, v)
	var rcvs []model.Receivable
	for _, r := range v.w.Receivables {
		if v.seesReceivable(r) {
			rcvs = append(rcvs, r)
		}
	}
	slices.SortFunc(rcvs, func(a, b model.Receivable) int { return strings.Compare(a.DueDate+a.ID, b.DueDate+b.ID) })

	// What is waiting for the viewer (the same items as the Home page's
	// "Waiting for you" list).
	var todo []string
	for _, r := range rcvs {
		label := s.invoiceLabel(v, r)
		for _, e := range v.w.Evidence {
			if e.ID == r.PendingEvidence && e.Cdtr == v.ID {
				todo = append(todo, "confirm or reject a reported payment of "+f.M(e.Amt.Value, e.Amt.Ccy)+" on invoice "+label)
			}
		}
		switch {
		case r.Buyer == v.ID && r.Status == model.RcvRegistered:
			todo = append(todo, "accept invoice "+label+", or leave it unaccepted")
		case r.Buyer == v.ID && r.Status == model.RcvAccepted && r.PendingEvidence == "" && r.DueDate <= day(7):
			todo = append(todo, "report payment of invoice "+label+", due "+r.DueDate)
		case r.Buyer == v.ID && r.Status == model.RcvDisputed:
			todo = append(todo, "resolve your dispute on invoice "+label)
		case r.Supplier == v.ID && r.Status == model.RcvAccepted && !hasConsent(v, r.ID):
			todo = append(todo, "give a lender consent on invoice "+label+", so it can be financed")
		}
	}
	for _, c := range v.w.Claims {
		if c.Holder == v.ID && c.Status == model.ClaimReserved {
			todo = append(todo, "fund or cancel your reservation "+c.ID+" of "+f.M(c.Outstanding, c.Amt.Ccy)+", which expires "+c.ExpiresAt)
		}
	}
	if len(todo) == 0 {
		f.Line("Needs your action: nothing.")
	} else {
		f.Line("Needs your action:")
		for _, t := range todo {
			f.Line("- %s", t)
		}
	}

	// Totals per currency, computed here so the model never adds up.
	type tot struct{ value, claimed, avail, mine int64 }
	tots := map[string]*tot{}
	open := 0
	for _, r := range rcvs {
		if r.Status != model.RcvAccepted {
			continue
		}
		open++
		t := tots[r.Amt.Ccy]
		if t == nil {
			t = &tot{}
			tots[r.Amt.Ccy] = t
		}
		t.value += r.Amt.Value
		t.claimed += r.Eligible.Claimed
		t.avail += r.Eligible.Available()
		for _, c := range v.w.Claims {
			if c.ReceivableID == r.ID && c.Holder == v.ID && c.Status.Open() && c.Type != model.ClaimHedge && c.Type != model.ClaimCover {
				t.mine += c.Outstanding
			}
		}
	}
	f.Line("Invoices you can see: %d, of which %d are accepted and open.", len(rcvs), open)
	for _, ccy := range []string{model.INR, model.USD, model.EUR} {
		if t := tots[ccy]; t != nil {
			line := "Open " + ccy + " invoices: total " + f.M(t.value, ccy) + "; claimed against them " + f.M(t.claimed, ccy) + "; still available " + f.M(t.avail, ccy)
			if v.isLender() {
				line += "; your own financing and charges on them " + f.M(t.mine, ccy)
			}
			f.Line("%s.", line)
		}
	}
	const most = 20
	if len(rcvs) > 0 {
		f.Line("Invoice by invoice, earliest due first:")
	}
	for i, r := range rcvs {
		if i == most {
			f.Line("(%d more invoices not listed.)", len(rcvs)-most)
			break
		}
		s.invoiceFacts(f, v, r)
	}
	for _, g := range v.w.Guarantees {
		if g.Guarantor != v.ID && g.Beneficiary != v.ID && g.MSME != v.ID {
			continue
		}
		f.Line("Guarantee %s from %s, for loans to %s, payable to %s: cover %s, used %s, left %s; %s, expires %s.",
			g.ID, nameFor(v, g.Guarantor), nameFor(v, g.MSME), nameFor(v, g.Beneficiary),
			f.M(g.Cover.Capacity, g.Ccy), f.M(g.Cover.Claimed, g.Ccy), f.M(g.Cover.Available(), g.Ccy),
			strings.ToLower(string(g.Status)), dateOf(g.ExpiresAt))
	}
	return f
}

func hasConsent(v viewer, rcvID string) bool {
	for _, c := range v.w.Consents {
		if c.ReceivableID == rcvID && c.WithdrawnAt == "" {
			return true
		}
	}
	return false
}

// invoiceLabel is the invoice's number for its supplier and buyer (who hold
// it off-ledger), and its ledger ID for everyone else, as on screen.
func (s *Server) invoiceLabel(v viewer, r model.Receivable) string {
	if v.Role == model.RoleSupplier || v.Role == model.RoleBuyer {
		if sub, ok := s.off.Subject(r.Fingerprint); ok && sub.Fields["number"] != "" {
			return sub.Fields["number"]
		}
	}
	return r.ID
}

// invoiceFacts describes one invoice as the viewer sees it: its figures, the
// claims the viewer may see, and one total for the claims it may not.
func (s *Server) invoiceFacts(f *explain.Facts, v viewer, r model.Receivable) {
	ccy := r.Amt.Ccy
	f.Line("Invoice %s: from %s to %s, %s, %s, issued %s, due %s.", s.invoiceLabel(v, r), nameFor(v, r.Supplier), nameFor(v, r.Buyer),
		f.M(r.Amt.Value, ccy), strings.ToLower(string(r.Status)), r.IssueDate, r.DueDate)
	f.Line("  Claimable value %s; already claimed %s; available %s.", f.M(r.Eligible.Capacity, ccy), f.M(r.Eligible.Claimed, ccy), f.M(r.Eligible.Available(), ccy))
	if r.FXExposure != nil {
		f.Line("  FX exposure %s; hedged %s; unhedged %s.", f.M(r.FXExposure.Capacity, ccy), f.M(r.FXExposure.Claimed, ccy), f.M(r.FXExposure.Available(), ccy))
	}
	if r.RealisationDue != "" {
		f.Line("  Export proceeds must be realised by %s.", r.RealisationDue)
	}
	if ccy != model.INR {
		fxFacts(f, v, r)
	}
	var seenElig, seenFX int64
	for _, c := range v.w.Claims {
		if c.ReceivableID != r.ID || !c.Status.Open() || !v.seesClaim(c) {
			continue
		}
		line := "  " + claimWords[c.Type] + " claim " + c.ID + " held by " + nameFor(v, c.Holder) + ": " + f.M(c.Outstanding, c.Amt.Ccy) + " outstanding, " + strings.ToLower(string(c.Status))
		if c.Status == model.ClaimReserved && c.ExpiresAt != "" {
			line += ", expires " + c.ExpiresAt
		}
		f.Line("%s.", line)
		switch c.Type {
		case model.ClaimFinancing, model.ClaimPledge:
			seenElig += c.Outstanding
		case model.ClaimHedge:
			seenFX += c.Outstanding
		}
	}
	if hidden := r.Eligible.Claimed - seenElig; hidden > 0 {
		f.Line("  Claims not shown to you (financing or charges): %s in total.", f.M(hidden, ccy))
	}
	if r.FXExposure != nil {
		if hidden := r.FXExposure.Claimed - seenFX; hidden > 0 {
			f.Line("  Hedges not shown to you: %s in total.", f.M(hidden, ccy))
		}
	}
	for _, e := range v.w.Evidence {
		if e.ID == r.PendingEvidence && (e.Dbtr == v.ID || e.Cdtr == v.ID || r.Supplier == v.ID) {
			f.Line("  A payment of %s by %s to %s is reported and waits for %s to confirm it.",
				f.M(e.Amt.Value, e.Amt.Ccy), nameFor(v, e.Dbtr), nameFor(v, e.Cdtr), nameFor(v, e.Cdtr))
		}
	}
	for _, c := range v.w.Consents {
		if c.ReceivableID != r.ID || c.WithdrawnAt != "" || (c.Lender != v.ID && r.Supplier != v.ID) {
			continue
		}
		var ps []string
		for _, p := range c.Purposes {
			ps = append(ps, claimWords[p])
		}
		f.Line("  Consent for %s to claim for %s, until %s.", nameFor(v, c.Lender), strings.Join(ps, " and "), dateOf(c.ExpiresAt))
	}
}

func dateOf(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}
