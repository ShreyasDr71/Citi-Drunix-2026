package contract

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/memledger"
	"capitaljaal/chaincode/model"
)

// The randomised invariant test: many random operations by every party,
// most of them refused, with the one rule checked after every commit by
// world.afterCommit. It also races pairs of transactions into one block, as
// endorsers on separate orgs would. What it proves:
//   - no sequence of calls takes any bucket past its capacity, or leaves a
//     bucket out of step with the claims drawing on it;
//   - no call ever ends in INTERNAL (an unforeseen state).

func TestRandomisedInvariant(t *testing.T) {
	commits := map[string]int{}
	refused := map[codes.Code]int{}
	for seed := uint64(1); seed <= 25; seed++ {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			w := randomRun(t, seed, 250)
			for fn, n := range w.commits {
				commits[fn] += n
			}
			for c, n := range w.refused {
				refused[c] += n
			}
		})
	}
	// Every path was exercised across the runs, not just refused.
	for _, fn := range []string{
		"ReserveFinancing", "CommitReservation", "CancelReservation", "ExpireReservation",
		"ReduceClaim", "ReleaseClaim", "TransferClaim", "AttachCover",
		"ReportPayment", "ConfirmPayment", "RejectPayment", "BookHedge", "PublishRate", "PledgeReceivable",
	} {
		if commits[fn] == 0 {
			t.Errorf("%s never committed", fn)
		}
	}
	if refused[codes.MVCCReadConflict] == 0 {
		t.Error("no race was ever lost")
	}
	t.Logf("commits %v", commits)
	t.Logf("refusals %v", refused)
}

type randomWorld struct {
	*world
	rng     *rand.Rand
	gte     map[string]string // lender -> its guarantee
	pending []string          // evidence awaiting a decision
	commits map[string]int
	refused map[codes.Code]int
}

func randomRun(t *testing.T, seed uint64, steps int) *randomWorld {
	w := &randomWorld{
		world:   newWorld(t),
		rng:     rand.New(rand.NewPCG(seed, 0x6a61616c)),
		gte:     map[string]string{},
		commits: map[string]int{},
		refused: map[codes.Code]int{},
	}
	w.must("ops", "SetConfig", obj{"reservationTtlSeconds": 600, "maxOpenReservations": 3, "rateMaxAgeSeconds": 3600})
	w.gte["bankA"] = w.issueGuarantee("bankA", 20*lakh, 8000, true)
	w.gte["bankB"] = w.issueGuarantee("bankB", 6*lakh, 5000, false)
	w.publishRate("USD", usdRate)

	ops := []func(){
		w.newInvoice, w.reserve, w.reserve, w.commit, w.commit, w.cancel, w.expire,
		w.reduce, w.release, w.transfer, w.attach, w.attach, w.report, w.decide, w.race,
		w.bookHedge, w.bookHedge, w.republish, w.pledge,
	}
	for range steps {
		ops[w.rng.IntN(len(ops))]()
	}
	return w
}

var lenders = []string{"bankA", "bankB"}

func (w *randomWorld) pick(xs []string) string { return xs[w.rng.IntN(len(xs))] }

func (w *randomWorld) lender() string { return w.pick(lenders) }

// amount is mostly sensible, sometimes too much, rarely zero.
func (w *randomWorld) amount(upTo int64) int64 {
	switch w.rng.IntN(10) {
	case 0:
		return 0
	case 1:
		return upTo + 1 + w.rng.Int64N(lakh)
	}
	if upTo < 1 {
		return 1
	}
	return 1 + w.rng.Int64N(upTo)
}

// try submits and records the outcome; INTERNAL fails the test.
func (w *randomWorld) try(who, fn string, req obj) (map[string]any, bool) {
	w.t.Helper()
	o := w.do(who, fn, req)
	if c := o.Code(); c != "" {
		if c == codes.Internal {
			w.t.Fatalf("%s by %s %v: INTERNAL %v", fn, who, req, o.Rejected)
		}
		w.refused[c]++
		return nil, false
	}
	w.commits[fn]++
	var out map[string]any
	if err := json.Unmarshal(o.Payload, &out); err != nil {
		w.t.Fatal(err)
	}
	return out, true
}

// sorted lists IDs from a set, so a run is reproducible from its seed.
func sorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// claimWhere picks a known claim matching keep, or "" if none.
func (w *randomWorld) claimWhere(keep func(model.Claim) bool) (model.Claim, bool) {
	var match []model.Claim
	for _, id := range sorted(w.claims) {
		if cl := w.claim(id); keep(cl) {
			match = append(match, cl)
		}
	}
	if len(match) == 0 {
		return model.Claim{}, false
	}
	return match[w.rng.IntN(len(match))], true
}

func (w *randomWorld) invoice() (model.Receivable, bool) {
	ids := sorted(w.rcvs)
	if len(ids) == 0 {
		return model.Receivable{}, false
	}
	return w.receivable(w.pick(ids)), true
}

// newInvoice keeps a handful of unpaid invoices in play.
func (w *randomWorld) newInvoice() {
	unpaid := 0
	for _, id := range sorted(w.rcvs) {
		if w.receivable(id).Status != model.RcvPaid {
			unpaid++
		}
	}
	if unpaid >= 5 {
		return
	}
	// One in three is an export invoice in dollars.
	req, purposes := w.invoiceReq((1+w.rng.Int64N(10))*lakh), []model.ClaimType{model.ClaimFinancing, model.ClaimPledge}
	if w.rng.IntN(3) == 0 {
		req, purposes = w.usdInvoiceReq((1+w.rng.Int64N(50))*1_000*usd), []model.ClaimType{model.ClaimFinancing, model.ClaimPledge, model.ClaimHedge}
	}
	out, ok := w.try("msme", "RegisterReceivable", req)
	if !ok {
		return
	}
	id := out["id"].(string)
	w.try("buyer", "AcceptReceivable", obj{"receivableId": id})
	for _, l := range lenders {
		if w.rng.IntN(4) > 0 { // usually, not always, consent
			w.consent(id, l, purposes...)
		}
	}
}

func (w *randomWorld) pledge() {
	if r, ok := w.invoice(); ok {
		w.try(w.lender(), "PledgeReceivable", obj{"receivableId": r.ID, "amount": w.amount(r.Eligible.Available())})
	}
}

func (w *randomWorld) bookHedge() {
	if r, ok := w.invoice(); ok {
		open := int64(0)
		if r.FXExposure != nil {
			open = r.FXExposure.Available()
		}
		w.try(w.lender(), "BookHedge", obj{"receivableId": r.ID, "amount": w.amount(open)})
	}
}

// republish attests a slightly moved USD rate, now; between republishes the
// rate may go stale and hedges and export registrations are refused.
func (w *randomWorld) republish() {
	w.try("rates", "PublishRate", obj{"ccy": "USD", "rateMicros": usdRate - 500_000 + w.rng.Int64N(1_000_000), "asOf": model.Stamp(w.now)})
}

func (w *randomWorld) reserve() {
	if r, ok := w.invoice(); ok {
		w.try(w.lender(), "ReserveFinancing", obj{"receivableId": r.ID, "amount": w.amount(r.Eligible.Available())})
	}
}

func (w *randomWorld) commit() {
	if cl, ok := w.claimWhere(func(c model.Claim) bool { return c.Status == model.ClaimReserved }); ok {
		w.try(cl.Holder, "CommitReservation", obj{"claimId": cl.ID, "amount": w.amount(cl.Outstanding)})
	}
}

func (w *randomWorld) cancel() {
	if cl, ok := w.claimWhere(func(c model.Claim) bool { return c.Status == model.ClaimReserved }); ok {
		w.try(cl.Holder, "CancelReservation", obj{"claimId": cl.ID})
	}
}

func (w *randomWorld) expire() {
	w.now = w.now.Add(time.Duration(w.rng.IntN(15)) * time.Minute)
	if cl, ok := w.claimWhere(func(c model.Claim) bool { return c.Status == model.ClaimReserved }); ok {
		w.try("msme", "ExpireReservation", obj{"claimId": cl.ID})
	}
}

func (w *randomWorld) active() (model.Claim, bool) {
	return w.claimWhere(func(c model.Claim) bool { return c.Status == model.ClaimActive })
}

func (w *randomWorld) reduce() {
	if cl, ok := w.active(); ok {
		w.try(cl.Holder, "ReduceClaim", obj{"claimId": cl.ID, "amount": w.amount(cl.Outstanding), "reason": model.ReasonPartialRepayment})
	}
}

func (w *randomWorld) release() {
	if cl, ok := w.active(); ok {
		w.try(cl.Holder, "ReleaseClaim", obj{"claimId": cl.ID, "reason": model.ReasonFacilityClosed})
	}
}

func (w *randomWorld) transfer() {
	if cl, ok := w.active(); ok {
		to := "bankA"
		if cl.Holder == "bankA" {
			to = "bankB"
		}
		w.try(cl.Holder, "TransferClaim", obj{"claimId": cl.ID, "to": to})
	}
}

func (w *randomWorld) attach() {
	if cl, ok := w.active(); ok {
		g := w.gte[cl.Holder] // usually its own guarantee; sometimes a rival's
		if w.rng.IntN(4) == 0 {
			g = w.gte[w.lender()]
		}
		w.try(cl.Holder, "AttachCover", obj{"claimId": cl.ID, "guaranteeId": g, "amount": w.amount(cl.Outstanding * 8 / 10)})
	}
}

func (w *randomWorld) report() {
	r, ok := w.invoice()
	if !ok {
		return
	}
	payee := "msme"
	if r.Eligible.Claimed > 0 || w.rng.IntN(3) == 0 {
		payee = w.lender()
	}
	if out, ok := w.try("buyer", "ReportPayment", w.paymentReq(r.ID, payee)); ok {
		w.pending = append(w.pending, out["id"].(string))
	}
}

func (w *randomWorld) decide() {
	if len(w.pending) == 0 {
		return
	}
	i := w.rng.IntN(len(w.pending))
	ev := w.evidence(w.pending[i])
	w.pending = slices.Delete(w.pending, i, i+1)
	fn := "ConfirmPayment"
	if w.rng.IntN(3) == 0 {
		fn = "RejectPayment"
	}
	w.try(ev.Cdtr, fn, obj{"evidenceId": ev.ID})
}

// race simulates two lenders' reservations on one invoice against the same
// state and orders them into one block: at most one can win.
func (w *randomWorld) race() {
	r, ok := w.invoice()
	if !ok {
		return
	}
	type sim struct {
		payload []byte
	}
	var txs []*memledger.Tx
	var sims []sim
	for _, l := range lenders {
		tx, o := w.l.Simulate(w.caller(l, nil), Invoke, "ReserveFinancing",
			args(obj{"receivableId": r.ID, "amount": 1 + w.rng.Int64N(r.Eligible.Available()+1)}))
		if tx == nil {
			if o.Rejected.Code == codes.Internal {
				w.t.Fatalf("race: INTERNAL %v", o.Rejected)
			}
			w.refused[o.Rejected.Code]++
			continue
		}
		txs = append(txs, tx)
		sims = append(sims, sim{o.Payload})
	}
	if len(txs) == 0 {
		return
	}
	res, err := w.l.CommitBlock(txs...)
	if err != nil {
		w.t.Fatal(err)
	}
	won := 0
	for i, rr := range res {
		if rr.Code != "" {
			w.refused[rr.Code]++
			continue
		}
		won++
		w.commits["ReserveFinancing"]++
		var cl model.Claim
		if err := json.Unmarshal(sims[i].payload, &cl); err != nil {
			w.t.Fatal(err)
		}
		w.claims[cl.ID] = true
	}
	if won > 1 {
		w.t.Fatalf("race on %s had %d winners", r.ID, won)
	}
	w.checkInvariant()
}
