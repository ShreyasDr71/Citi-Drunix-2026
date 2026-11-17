package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"capitaljaal/app/internal/cast"
	"capitaljaal/app/internal/fabric"
	"capitaljaal/app/internal/risk"
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Demo Mode: each scenario runs real transactions on the network, one step
// at a time, streamed as NDJSON so the UI (and verify.py) see each step as
// it lands. Scenarios create their own invoices, so they can be rerun.

type demoStep struct {
	N        int           `json:"n"`
	Title    string        `json:"title"`
	Say      string        `json:"say"`
	Actor    string        `json:"actor,omitempty"`
	Fn       string        `json:"fn,omitempty"`
	Result   *txResponse   `json:"result,omitempty"`
	Legs     []txResponse  `json:"legs,omitempty"`
	Estimate *estimateCard `json:"estimate,omitempty"`
	// Expect is what the step is meant to show; OK is whether it did.
	Expect string `json:"expect"`
	OK     bool   `json:"ok"`
}

type estimateCard struct {
	Label     string        `json:"label"`
	Estimate  int64         `json:"estimate"`
	Formatted string        `json:"formatted"`
	Status    string        `json:"status"`
	Reasons   []risk.Reason `json:"reasons"`
	Waterfall []risk.Step   `json:"waterfall"`
	Hash      string        `json:"resultHash"`
}

type demoRun struct {
	s    *Server
	ctx  context.Context
	ws   string
	w    http.ResponseWriter
	n    int
	ok   bool
	tag  string
	vals map[string]string
}

func (d *demoRun) emit(st demoStep) {
	d.n++
	st.N = d.n
	if !st.OK {
		d.ok = false
	}
	b, _ := json.Marshal(st)
	_, _ = d.w.Write(append(b, '\n'))
	if f, ok := d.w.(http.Flusher); ok {
		f.Flush()
	}
}

// tx runs one write and emits it as a step, checking the expected outcome
// ("COMMITTED", or a code such as "INSUFFICIENT_AVAILABLE").
func (d *demoRun) tx(title, say, who, fn string, b txBody, expect string) txResponse {
	m, _ := cast.Get(who)
	res := d.s.write(d.ctx, d.ws, m, fn, b)
	ok := res.Outcome == expect || (expect != fabric.Committed && string(res.Code) == expect)
	d.emit(demoStep{Title: title, Say: say, Actor: who, Fn: fn, Result: &res, Expect: expect, OK: ok})
	return res
}

func id(res txResponse) string {
	var out map[string]any
	_ = json.Unmarshal(res.Payload, &out)
	s, _ := out["id"].(string)
	return s
}

func (s *Server) demo(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	sc := strings.ToUpper(r.PathValue("id"))
	run, ok := scenarios[sc]
	if !ok {
		fail(w, http.StatusNotFound, string(codes.NotFound), "scenarios: A, B, C, D")
		return
	}
	l := s.lock(ws)
	if !l.TryLock() {
		fail(w, http.StatusConflict, "BUSY", "another scenario is running in this workspace")
		return
	}
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	d := &demoRun{s: s, ctx: ctx, ws: ws, w: w, ok: true, tag: strings.ToUpper(newID("", 2)), vals: map[string]string{}}
	run(d)
	b, _ := json.Marshal(map[string]any{"done": true, "scenario": sc, "ok": d.ok, "steps": d.n})
	_, _ = w.Write(append(b, '\n'))
}

var scenarios = map[string]func(*demoRun){
	"A": scenarioA,
	"B": scenarioB,
	"C": scenarioC,
	"D": scenarioD,
}

// newInvoice registers, accepts and consents a fresh invoice for a scenario.
func (d *demoRun) newInvoice(supplier, buyer string, amt model.Amt, dueDays, exportDays int, consents map[string][]model.ClaimType) (string, bool) {
	sup, _ := cast.Get(supplier)
	req := map[string]any{"buyer": buyer, "amt": amt, "issueDate": day(0), "dueDate": day(dueDays)}
	if amt.Ccy != model.INR {
		req["exportDate"] = day(exportDays)
	}
	num := fmt.Sprintf("%s/DEMO/%s", strings.ToUpper(sup.Short[:3]), d.tag)
	res := d.tx("Register the invoice", fmt.Sprintf("%s registers invoice %s for %s. Its number and GSTIN stay off-ledger; the ledger gets a keyed fingerprint and the document's digest.", sup.Short, num, money(amt)),
		supplier, "RegisterReceivable", txBody{Req: req, InvoiceNo: num}, fabric.Committed)
	rid := id(res)
	if rid == "" {
		return "", false
	}
	buy, _ := cast.Get(buyer)
	if r := d.tx("Buyer accepts", buy.Short+" accepts the invoice. Only the buyer can, and only an accepted invoice can be financed.",
		buyer, "AcceptReceivable", txBody{Req: map[string]any{"receivableId": rid}}, fabric.Committed); !r.OK() {
		return rid, false
	}
	for _, lender := range []string{"bankA", "bankB"} {
		ps, ok := consents[lender]
		if !ok {
			continue
		}
		names := make([]string, len(ps))
		for i, p := range ps {
			names[i] = strings.ToLower(string(p))
		}
		lm, _ := cast.Get(lender)
		if r := d.tx("Consent to "+lm.Short, fmt.Sprintf("%s consents to %s claiming for %s, expiring in 30 days.", sup.Short, lm.Short, strings.Join(names, " and ")),
			supplier, "GrantConsent", txBody{Req: map[string]any{"receivableId": rid, "lender": lender, "purposes": ps, "expiresAt": stamp(30 * 24 * time.Hour)}}, fabric.Committed); !r.OK() {
			return rid, false
		}
	}
	return rid, true
}

func money(a model.Amt) string {
	if a.Ccy == model.INR {
		return risk.FormatINR(a.Value)
	}
	return fmt.Sprintf("US$%s", strings.TrimPrefix(risk.FormatINR(a.Value), "₹"))
}

// A. Two banks, one invoice.
func scenarioA(d *demoRun) {
	fin := []model.ClaimType{model.ClaimFinancing, model.ClaimPledge}
	rid, ok := d.newInvoice("msme", "buyer", model.Amt{Ccy: "INR", Value: 9 * lakh}, 45, 0, map[string][]model.ClaimType{"bankA": fin, "bankB": fin})
	if !ok {
		return
	}
	legs := d.s.runRace(d.ctx, d.ws, raceBody{ReceivableID: rid, Legs: []raceLeg{{As: "bankA", Amount: 6 * lakh}, {As: "bankB", Amount: 5 * lakh}}})
	var winner, loser *txResponse
	for i := range legs {
		if legs[i].OK() {
			winner = &legs[i]
		} else {
			loser = &legs[i]
		}
	}
	raceOK := winner != nil && loser != nil && loser.Outcome == fabric.Invalid && loser.Code == "MVCC_READ_CONFLICT"
	d.emit(demoStep{Title: "Both banks reserve at the same instant", Fn: "ReserveFinancing", Legs: legs, Expect: "one COMMITTED, one MVCC_READ_CONFLICT", OK: raceOK,
		Say: "BankA asks for ₹6,00,000 and BankB for ₹5,00,000 against the same ₹9,00,000 invoice. Both proposals are endorsed against the same state; the orderers put them in one order, and validation lets only the first through. Nothing was double-counted."})
	if winner == nil || loser == nil {
		return
	}
	other := loser.Actor
	om, _ := cast.Get(other)
	left := 9*lakh - 6*lakh
	if winner.Actor == "bankB" {
		left = 9*lakh - 5*lakh
	}
	amount := int64(5 * lakh)
	if other == "bankA" {
		amount = 6 * lakh
	}
	d.tx(om.Short+" retries", fmt.Sprintf("%s retries against the new state. Only %s is left, so the chaincode refuses at endorsement and nothing is ordered.", om.Short, risk.FormatINR(left)),
		other, "ReserveFinancing", txBody{Req: map[string]any{"receivableId": rid, "amount": amount}}, string(codes.InsufficientAvailable))
	d.tx("BankB tries to take a charge on it", "BankB now tries to take ₹5,00,000 of the same invoice as security for a credit line, by hypothecation. A charge draws on the same value as financing, so it is refused.",
		"bankB", "PledgeReceivable", txBody{Req: map[string]any{"receivableId": rid, "amount": 5 * lakh}}, string(codes.PledgeExceedsAvailable))
}

// B. Same rule, export invoice.
func scenarioB(d *demoRun) {
	fx := []model.ClaimType{model.ClaimFinancing, model.ClaimHedge}
	rid, ok := d.newInvoice("exporter", "usbuyer", model.Amt{Ccy: "USD", Value: 50_000 * usd}, 75, -2, map[string][]model.ClaimType{"bankA": fx, "bankB": fx})
	if !ok {
		return
	}
	d.tx("BankA hedges US$40,000", "BankA books an FX forward for US$40,000 of the exposure. The dealt rate is private terms: only BankA and Trade hold it; everyone else holds a hash.",
		"bankA", "BookHedge", txBody{Req: map[string]any{"receivableId": rid, "amount": 40_000 * usd}, Terms: map[string]any{"product": "FX forward", "forwardRate": "83.90", "settlementDays": 75}}, fabric.Committed)
	d.tx("BankB tries US$30,000", "BankB tries to hedge US$30,000 of the same invoice. Only US$10,000 of exposure is open, so it is refused: the same rule that stops double financing stops over-hedging.",
		"bankB", "BookHedge", txBody{Req: map[string]any{"receivableId": rid, "amount": 30_000 * usd}}, string(codes.HedgeExceedsExposure))
}

// C. The whole picture: the capacity estimate, domestic first, then export.
func scenarioC(d *demoRun) {
	m, _ := cast.Get("msme")
	wd, err := d.s.load(d.ctx, m.MSP, d.ws)
	if err != nil {
		d.emit(demoStep{Title: "Read state", Say: err.Error(), Expect: "state database answers"})
		return
	}
	v := viewer{Member: m, w: wd}
	in, _ := d.s.estimateInput(v, "msme")
	card := func(label string, in risk.Input) *estimateCard {
		r := risk.Estimate(in)
		top := r.Reasons
		if len(top) > 8 {
			top = top[:8]
		}
		return &estimateCard{Label: label, Estimate: r.Estimate, Formatted: risk.FormatINR(r.Estimate), Status: r.Status, Reasons: top, Waterfall: r.Waterfall, Hash: r.ResultHash}
	}
	dom := in
	dom.Receivables = nil
	for _, rc := range in.Receivables {
		if rc.Ccy == model.INR {
			dom.Receivables = append(dom.Receivables, rc)
		}
	}
	c1 := card("Domestic invoices only", dom)
	d.emit(demoStep{Title: "Domestic first", Estimate: c1, Expect: "concentration cap, late payer, guarantee uplift, hypothecated value", OK: hasReasons(c1, "CONCENTRATION_CAP", "MSMED_LATE_PAYER", "GUARANTEE_UPLIFT", "PLEDGED_VALUE"),
		Say: "Kavach Auto's indicative capacity from its domestic invoices: one buyer group is capped at 40%, the buyer that pays MSMEs late takes a penalty, the guarantee lifts it, and value already financed or hypothecated on the ledger comes off."})
	c2 := card("With the export invoice", in)
	d.emit(demoStep{Title: "Add the export invoice", Estimate: c2, Expect: "unhedged FX haircut and hedge offset", OK: hasReasons(c2, "UNHEDGED_FX_EXPOSURE", "HEDGE_OFFSET"),
		Say: "The US$20,000 export invoice is valued at the attested USD/INR rate. Its unhedged part takes a volatility haircut; the part BankA hedged gets most of it back."})
	st := in
	st.Stress.INRAppreciationBps = 500
	c3 := card("Stress: INR 5% stronger", st)
	d.emit(demoStep{Title: "Stress test: INR +5%", Estimate: c3, Expect: "lower estimate under INR stress", OK: c3.Estimate < c2.Estimate && hasReasons(c3, "STRESS_INR_APPRECIATION"),
		Say: "If the rupee strengthens 5%, the dollar invoice is worth less in rupees and the estimate falls. Every number is a stated rule with a reason; the same inputs always give the same hash."})
}

func hasReasons(c *estimateCard, want ...string) bool {
	found := map[string]bool{}
	for _, r := range c.Reasons {
		found[r.Code] = true
	}
	for _, s := range c.Waterfall {
		if s.Code != "" && s.Amount != 0 {
			found[s.Code] = true
		}
	}
	for _, w := range want {
		if !found[w] {
			return false
		}
	}
	return true
}

// D. Money arrives, everything releases.
func scenarioD(d *demoRun) {
	rid, ok := d.newInvoice("msme", "buyer", model.Amt{Ccy: "INR", Value: 5 * lakh}, 40, 0,
		map[string][]model.ClaimType{"bankA": {model.ClaimFinancing}, "bankB": {model.ClaimPledge}})
	if !ok {
		return
	}
	rsv := d.tx("BankA reserves ₹4,00,000", "BankA holds ₹4,00,000 while it decides; the reservation expires on its own if BankA walks away.",
		"bankA", "ReserveFinancing", txBody{Req: map[string]any{"receivableId": rid, "amount": 4 * lakh}}, fabric.Committed)
	fin := d.tx("BankA funds it", "BankA commits the reservation. Its rate and tenor go to BankA's private collection; the ledger records only their hash.",
		"bankA", "CommitReservation", txBody{Req: map[string]any{"claimId": id(rsv), "amount": 4 * lakh}, Terms: map[string]any{"ratePctPa": "11.10", "tenorDays": 40}}, fabric.Committed)
	finID := id(fin)
	gte := ""
	if m, ok := cast.Get("bankA"); ok {
		if wd, err := d.s.load(d.ctx, m.MSP, d.ws); err == nil {
			for _, g := range wd.Guarantees {
				if g.Beneficiary == "bankA" && g.MSME == "msme" && g.Status == model.GuaranteeActive && g.Cover.Available() >= 3*lakh/2 {
					gte = g.ID
				}
			}
		}
	}
	d.tx("Guarantee cover attached", "BankA attaches ₹1,50,000 of Sahyog Fund's guarantee to the financing.",
		"bankA", "AttachCover", txBody{Req: map[string]any{"claimId": finID, "guaranteeId": gte, "amount": 3 * lakh / 2}}, fabric.Committed)
	d.tx("BankB takes a charge", "BankB takes ₹1,00,000 of the invoice as security for Kavach Auto's credit line, by hypothecation.",
		"bankB", "PledgeReceivable", txBody{Req: map[string]any{"receivableId": rid, "amount": lakh}}, fabric.Committed)
	pay := d.tx("Buyer reports payment", "Sahyadri Vehicles pays BankA, the financier, by domestic transfer. The API issues a simulated UTR-style reference; the ledger gets only its keyed hash. Nothing is released yet: payment evidence is two-sided.",
		"buyer", "ReportPayment", txBody{Req: map[string]any{"receivableId": rid, "payee": "bankA", "amt": model.Amt{Ccy: "INR", Value: 5 * lakh}, "source": model.SourceDomesticTransfer}}, fabric.Committed)
	ref := ""
	if pay.OffLedger != nil {
		ref = pay.OffLedger["reference"]
	}
	conf := d.tx("BankA confirms: everything releases", "BankA confirms it received the money. In one transaction the financing is settled, the guarantee cover freed and BankB's charge released. Either all of it commits or none of it does.",
		"bankA", "ConfirmPayment", txBody{Req: map[string]any{"evidenceId": id(pay)}}, fabric.Committed)
	_ = conf

	// Replay the same reference against another open invoice of the buyer.
	m, _ := cast.Get("buyer")
	if wd, err := d.s.load(d.ctx, m.MSP, d.ws); err == nil && ref != "" {
		v := viewer{Member: m, w: wd}
		snap := d.s.snapshotFor(d.ws, v)
		for _, rc := range snap.Receivables {
			if rc.Status == model.RcvAccepted && rc.PendingEvidence == "" && rc.Amt.Ccy == model.INR && !model.PastDue(rc.DueDate, time.Now()) && len(rc.PayTo) == 1 {
				d.tx("A replayed reference", "The same transfer reference is offered again as proof of paying a different invoice. A reference is usable once on the network, so it is refused.",
					"buyer", "ReportPayment", txBody{Req: map[string]any{"receivableId": rc.ID, "payee": rc.PayTo[0], "amt": rc.Amt, "source": model.SourceDomesticTransfer}, Reference: ref},
					string(codes.DuplicatePaymentReference))
				break
			}
		}
	}

	// Export variant: a USD realisation with a UETR closes the hedge.
	xid, ok := d.newInvoice("exporter", "usbuyer", model.Amt{Ccy: "USD", Value: 10_000 * usd}, 60, -1, map[string][]model.ClaimType{"bankA": {model.ClaimHedge}})
	if !ok {
		return
	}
	d.tx("BankA hedges the export invoice", "BankA books a US$10,000 forward against the exporter's invoice.",
		"bankA", "BookHedge", txBody{Req: map[string]any{"receivableId": xid, "amount": 10_000 * usd}, Terms: map[string]any{"product": "FX forward", "forwardRate": "83.70"}}, fabric.Committed)
	xp := d.tx("Overseas buyer pays", "Harborline Apparel pays US$10,000 by cross-border transfer; the reference is a UETR. It is owed to the exporter: no one financed it.",
		"usbuyer", "ReportPayment", txBody{Req: map[string]any{"receivableId": xid, "payee": "exporter", "amt": model.Amt{Ccy: "USD", Value: 10_000 * usd}, "source": model.SourceCrossBorderUETR}}, fabric.Committed)
	d.tx("Exporter confirms realisation", "Noyyal Knitwear confirms the proceeds arrived. The invoice is paid and BankA's hedge closes with it.",
		"exporter", "ConfirmPayment", txBody{Req: map[string]any{"evidenceId": id(xp)}}, fabric.Committed)
}
