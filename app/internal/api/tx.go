package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"capitaljaal/app/internal/cast"
	"capitaljaal/app/internal/fabric"
	"capitaljaal/app/internal/offledger"
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/contract"
	"capitaljaal/chaincode/model"
)

// txBody is a write request.
type txBody struct {
	As  string         `json:"as"`
	Req map[string]any `json:"req"`
	// Terms are private terms, sent in the transient map; the API computes
	// the hash recorded on the ledger.
	Terms map[string]any `json:"terms,omitempty"`
	// InvoiceNo, for RegisterReceivable: the invoice's number, kept
	// off-ledger; the API computes the fingerprint and document digest.
	InvoiceNo string `json:"invoiceNo,omitempty"`
	// Reference, for ReportPayment: reuse a rail reference (to show a
	// replay being refused). Empty issues a new simulated one.
	Reference string `json:"reference,omitempty"`
}

// txResponse is a write's outcome plus anything the API prepared off-ledger.
type txResponse struct {
	fabric.Result
	Actor     string            `json:"actor"`
	ActorMSP  string            `json:"actorMsp"`
	OffLedger map[string]string `json:"offLedger,omitempty"`
}

// writes is every chaincode function that writes, except the bootstrap and
// registration steps, which only seeding performs.
var writes = func() map[string]bool {
	out := map[string]bool{}
	for fn, w := range contract.Functions() {
		if w && fn != "Bootstrap" && fn != "RegisterParticipant" {
			out[fn] = true
		}
	}
	return out
}()

var termsFns = map[string]bool{"CommitReservation": true, "SetClaimTerms": true, "BookHedge": true, "PledgeReceivable": true}

func (s *Server) tx(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	fn := r.PathValue("fn")
	if !writes[fn] {
		fail(w, http.StatusNotFound, string(codes.UnknownFunc), fn+" is not a write this API offers")
		return
	}
	var b txBody
	if err := readJSON(r, &b); err != nil {
		fail(w, http.StatusBadRequest, string(codes.BadRequest), err.Error())
		return
	}
	m, ok := member(w, b.As)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.write(ctx, ws, m, fn, b))
}

// write prepares the off-ledger side of a request, then submits it.
func (s *Server) write(ctx context.Context, ws string, m cast.Member, fn string, b txBody) txResponse {
	req := plain(b.Req)
	off := map[string]string{}
	var transient map[string][]byte
	refuse := func(code codes.Code, detail string) txResponse {
		res := fabric.Result{Outcome: fabric.Rejected, Code: code, Fn: fn, Detail: detail}
		if info, ok := codes.Lookup(code); ok {
			res.Reason = info.Reason
		}
		rcv, _ := req["receivableId"].(string)
		s.off.LogRejection(offledger.Rejection{WS: ws, Actor: m.ID, Fn: fn, Outcome: res.Outcome, Code: string(code), Detail: detail, ReceivableID: rcv})
		return txResponse{Result: res, Actor: m.ID, ActorMSP: m.MSP}
	}

	switch fn {
	case "RegisterReceivable":
		if _, has := req["fingerprint"]; !has && b.InvoiceNo != "" {
			buyer, _ := req["buyer"].(string)
			amt, _ := toAmt(req["amt"])
			issue, _ := req["issueDate"].(string)
			due, _ := req["dueDate"].(string)
			fp, dd, err := s.invoiceRefs(ws, m.ID, buyer, b.InvoiceNo, amt, issue, due)
			if err != nil {
				return refuse(codes.BadRequest, err.Error())
			}
			req["fingerprint"], req["docDigest"] = fp, dd
			off["invoiceNo"], off["fingerprint"], off["docDigest"] = b.InvoiceNo, fp, dd
		}
	case "ReportPayment":
		if _, has := req["refHash"]; !has {
			src, _ := req["source"].(string)
			ref, h, err := s.reference(src, b.Reference)
			if err != nil {
				return refuse(codes.BadRequest, err.Error())
			}
			req["refHash"] = h
			off["source"], off["reference"], off["refHash"] = src, ref, h
		}
	}
	if b.Terms != nil {
		if !termsFns[fn] {
			return refuse(codes.BadRequest, fn+" takes no private terms")
		}
		b.Terms["simulated"] = true
		tr, h, err := termsTransient(b.Terms)
		if err != nil {
			return refuse(codes.BadRequest, err.Error())
		}
		transient, req["termsHash"] = tr, h
		off["termsHash"] = h
	}
	res := s.submit(ctx, ws, m, fn, req, transient)
	out := txResponse{Result: res, Actor: m.ID, ActorMSP: m.MSP}
	if len(off) > 0 {
		out.OffLedger = off
	}
	return out
}

// plain round-trips a request through JSON, so typed Go values (from Demo
// Mode) and decoded client JSON look the same: strings, maps, int64s.
func plain(v map[string]any) map[string]any {
	b, _ := json.Marshal(v)
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	out := map[string]any{}
	_ = d.Decode(&out)
	return normalise(out)
}

// normalise turns json.Number into int64 (or float64), so amounts reach the
// chaincode as JSON integers.
func normalise(v map[string]any) map[string]any {
	out := make(map[string]any, len(v))
	for k, x := range v {
		out[k] = normaliseValue(x)
	}
	return out
}

func normaliseValue(x any) any {
	switch t := x.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, _ := t.Float64()
		return f
	case map[string]any:
		return normalise(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = normaliseValue(e)
		}
		return out
	}
	return x
}

func toAmt(v any) (model.Amt, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return model.Amt{}, false
	}
	a := model.Amt{}
	a.Ccy, _ = m["ccy"].(string)
	switch n := m["value"].(type) {
	case int64:
		a.Value = n
	case float64:
		a.Value = int64(n)
	}
	return a, true
}

// query evaluates a read-only chaincode function on the caller's own Lite
// Peer: the chaincode's own need-to-know checks apply.
func (s *Server) query(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	fn := r.PathValue("fn")
	if writes, known := contract.Functions()[fn]; !known || writes {
		fail(w, http.StatusNotFound, string(codes.UnknownFunc), fn+" is not a query")
		return
	}
	var b txBody
	if err := readJSON(r, &b); err != nil {
		fail(w, http.StatusBadRequest, string(codes.BadRequest), err.Error())
		return
	}
	m, ok := member(w, b.As)
	if !ok {
		return
	}
	req := plain(b.Req)
	req["ws"] = ws
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out, err := s.led.Evaluate(ctx, m.Signer, fn, req)
	if err != nil {
		var ce *codes.Error
		if errors.As(err, &ce) {
			info, _ := codes.Lookup(ce.Code)
			writeJSON(w, http.StatusOK, map[string]any{"outcome": fabric.Rejected, "code": ce.Code, "reason": info.Reason, "detail": ce.Detail})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"outcome": fabric.Failed, "detail": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"outcome": "OK", "result": json.RawMessage(out)})
}

// ---------------------------------------------------------------------------
// race

type raceLeg struct {
	As     string `json:"as"`
	Amount int64  `json:"amount"`
	// Fn is ReserveFinancing (default), PledgeReceivable or BookHedge.
	Fn string `json:"fn,omitempty"`
}

type raceBody struct {
	ReceivableID string    `json:"receivableId"`
	Legs         []raceLeg `json:"legs"`
}

// race endorses every leg against the same state first, then submits them
// all at once: the network orders them, and validation lets one win (B2).
func (s *Server) race(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	var b raceBody
	if err := readJSON(r, &b); err != nil || len(b.Legs) < 2 || len(b.Legs) > 4 {
		fail(w, http.StatusBadRequest, string(codes.BadRequest), "send a receivableId and 2-4 legs")
		return
	}
	for _, l := range b.Legs {
		if _, ok := member(w, l.As); !ok {
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, map[string]any{"legs": s.runRace(ctx, ws, b)})
}

func (s *Server) runRace(ctx context.Context, ws string, b raceBody) []txResponse {
	pend := make([]*fabric.Pending, len(b.Legs))
	var wg sync.WaitGroup
	for i, l := range b.Legs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, _ := cast.Get(l.As)
			fn := l.Fn
			if fn == "" {
				fn = "ReserveFinancing"
			}
			pend[i] = s.led.Endorse(ctx, m.Signer, ws, fn, map[string]any{"ws": ws, "receivableId": b.ReceivableID, "amount": l.Amount}, nil)
		}()
	}
	wg.Wait()
	out := make([]txResponse, len(b.Legs))
	for i, l := range b.Legs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, _ := cast.Get(l.As)
			res := s.led.Submit(ctx, pend[i])
			if !res.OK() {
				s.off.LogRejection(offledger.Rejection{WS: ws, Actor: m.ID, Fn: res.Fn, Outcome: res.Outcome, Code: string(res.Code), Detail: res.Detail, TxID: res.TxID, ReceivableID: b.ReceivableID})
			}
			out[i] = txResponse{Result: res, Actor: m.ID, ActorMSP: m.MSP}
		}()
	}
	wg.Wait()
	return out
}

func atoi(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}
