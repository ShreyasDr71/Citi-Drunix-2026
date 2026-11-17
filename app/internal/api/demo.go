package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Demo Mode: three scenarios the presenter clicks through by hand. Setting
// one up writes only its starting state as real transactions: a fresh
// invoice, the buyer's acceptance, the supplier's consents, and the claim
// BankA already holds. The claim that is accepted or refused is left for the
// presenter to make in the console, signed in as BankB. Each setup makes a
// new invoice, so a scenario can be set up again at any time.

// demoMove is one click the presenter makes, and what it should produce.
type demoMove struct {
	As     string    `json:"as"`
	Fn     string    `json:"fn"`
	Action string    `json:"action"` // the form's title in the console
	Amt    model.Amt `json:"amt"`
	Expect string    `json:"expect"` // COMMITTED, or the refusal code
}

// demoInfo is a scenario: its amounts and clicks, and once set up, its
// invoice.
type demoInfo struct {
	Scenario     string     `json:"scenario"`
	ReceivableID string     `json:"receivableId,omitempty"` // empty until set up
	InvoiceNo    string     `json:"invoiceNo,omitempty"`
	Amt          model.Amt  `json:"amt"`
	Holding      model.Amt  `json:"holding"` // what BankA already holds on it
	Moves        []demoMove `json:"moves"`
}

// demoScenario is one scenario's starting state and the clicks that follow.
type demoScenario struct {
	supplier, buyer string
	amt             model.Amt
	consents        []model.ClaimType
	holdFn          string // BankA's existing claim: ReserveFinancing (then funded) or BookHedge
	hold            int64
	terms           map[string]any
	moves           []demoMove
}

func inr(v int64) model.Amt  { return model.Amt{Ccy: model.INR, Value: v} }
func usdA(v int64) model.Amt { return model.Amt{Ccy: "USD", Value: v} }

var demoScenarios = map[string]demoScenario{
	// 1. Accepted: BankA has funded ₹4,00,000 of a ₹10,00,000 invoice;
	// BankB's ₹5,00,000 fits in the ₹6,00,000 left.
	"1": {supplier: "msme", buyer: "buyer", amt: inr(10 * lakh), consents: []model.ClaimType{model.ClaimFinancing, model.ClaimPledge},
		holdFn: "ReserveFinancing", hold: 4 * lakh, terms: map[string]any{"simulated": true, "ratePctPa": "11.25", "tenorDays": 45},
		moves: []demoMove{{As: "bankB", Fn: "ReserveFinancing", Action: "Reserve financing", Amt: inr(5 * lakh), Expect: "COMMITTED"}}},
	// 2. Refused: BankA has funded ₹7,00,000 of a ₹10,00,000 invoice;
	// BankB's ₹5,00,000 does not fit in the ₹3,00,000 left.
	"2": {supplier: "msme", buyer: "buyer", amt: inr(10 * lakh), consents: []model.ClaimType{model.ClaimFinancing, model.ClaimPledge},
		holdFn: "ReserveFinancing", hold: 7 * lakh, terms: map[string]any{"simulated": true, "ratePctPa": "11.10", "tenorDays": 45},
		moves: []demoMove{{As: "bankB", Fn: "ReserveFinancing", Action: "Reserve financing", Amt: inr(5 * lakh), Expect: string(codes.InsufficientAvailable)}}},
	// 3. Export: BankA has hedged US$40,000 of a US$50,000 invoice. BankB's
	// US$30,000 hedge is refused; US$10,000, what is left, is accepted.
	"3": {supplier: "exporter", buyer: "usbuyer", amt: usdA(50_000 * usd), consents: []model.ClaimType{model.ClaimFinancing, model.ClaimHedge},
		holdFn: "BookHedge", hold: 40_000 * usd, terms: map[string]any{"simulated": true, "product": "FX forward", "forwardRate": "83.90", "settlementDays": 75},
		moves: []demoMove{
			{As: "bankB", Fn: "BookHedge", Action: "Book a hedge", Amt: usdA(30_000 * usd), Expect: string(codes.HedgeExceedsExposure)},
			{As: "bankB", Fn: "BookHedge", Action: "Book a hedge", Amt: usdA(10_000 * usd), Expect: "COMMITTED"},
		}},
}

var demoOrder = []string{"1", "2", "3"}

// demoList reports the scenarios set up in the caller's workspace.
func (s *Server) demoList(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scenarios": s.demoState(ws)})
}

func (s *Server) demoState(ws string) map[string]*demoInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]*demoInfo{}
	for _, id := range demoOrder {
		if info := s.demos[ws][id]; info != nil {
			out[id] = info
		} else {
			out[id] = demoScenarios[id].info(id)
		}
	}
	return out
}

// info is a scenario's amounts and clicks, before any invoice exists.
func (sc demoScenario) info(id string) *demoInfo {
	return &demoInfo{Scenario: id, Amt: sc.amt, Holding: model.Amt{Ccy: sc.amt.Ccy, Value: sc.hold}, Moves: sc.moves}
}

// demo sets up one scenario ("1", "2", "3") or all three ("all").
func (s *Server) demo(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	ids := []string{id}
	if id == "all" {
		ids = demoOrder
	} else if _, ok := demoScenarios[id]; !ok {
		fail(w, http.StatusNotFound, string(codes.NotFound), "scenarios: 1, 2, 3, all")
		return
	}
	l := s.lock(ws)
	if !l.TryLock() {
		fail(w, http.StatusConflict, "BUSY", "a scenario is already being set up in this workspace")
		return
	}
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	var steps []func() error
	for _, id := range ids {
		steps = append(steps, func() error {
			info, err := s.demoSetup(ctx, ws, id)
			if err != nil {
				return fmt.Errorf("scenario %s: %w", id, err)
			}
			s.mu.Lock()
			if s.demos[ws] == nil {
				s.demos[ws] = map[string]*demoInfo{}
			}
			s.demos[ws][id] = info
			s.mu.Unlock()
			return nil
		})
	}
	if err := parallel(steps...); err != nil {
		logf("demo %s: %v", ws, err)
		fail(w, http.StatusInternalServerError, "SETUP_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scenarios": s.demoState(ws)})
}

// demoSetup writes one scenario's starting state on a fresh invoice.
func (s *Server) demoSetup(ctx context.Context, ws, id string) (*demoInfo, error) {
	sc := demoScenarios[id]
	short := map[string]string{"msme": "KAV", "exporter": "NKE"}[sc.supplier]
	number := fmt.Sprintf("%s/DEMO-%s/%s", short, id, strings.ToUpper(newID("", 2)))
	sp := invoiceSpec{supplier: sc.supplier, buyer: sc.buyer, number: number, amt: sc.amt, issue: -3, due: 60, accept: true,
		consents: map[string][]model.ClaimType{"bankA": sc.consents, "bankB": sc.consents}}
	if sc.amt.Ccy != model.INR {
		sp.export = -2
	}
	rid, err := s.invoice(ctx, ws, sp)
	if err != nil {
		return nil, err
	}
	tr, th, err := termsTransient(sc.terms)
	if err != nil {
		return nil, err
	}
	switch sc.holdFn {
	case "BookHedge":
		_, err = s.must(ctx, ws, "bankA", "BookHedge", map[string]any{"receivableId": rid, "amount": sc.hold, "termsHash": th}, tr)
	default:
		var rsv map[string]any
		if rsv, err = s.must(ctx, ws, "bankA", "ReserveFinancing", map[string]any{"receivableId": rid, "amount": sc.hold}, nil); err == nil {
			_, err = s.must(ctx, ws, "bankA", "CommitReservation", map[string]any{"claimId": rsv["id"], "amount": sc.hold, "termsHash": th}, tr)
		}
	}
	if err != nil {
		return nil, err
	}
	info := sc.info(id)
	info.ReceivableID, info.InvoiceNo = rid, number
	return info, nil
}
