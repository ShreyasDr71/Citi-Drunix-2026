package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"capitaljaal/app/internal/cast"
	"capitaljaal/app/internal/fabric"
	"capitaljaal/app/internal/offledger"
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Workspace states.
const (
	wsSeeding = "SEEDING"
	wsReady   = "READY"
	wsFailed  = "FAILED"
)

// Money helpers: INR in paise, USD in cents.
const (
	rupee = int64(100)
	lakh  = 100_000 * rupee
	usd   = int64(100)
)

// USDRateMicros is the seeded reference rate (INR per USD x 1e6).
const USDRateMicros = 83_250_000

type progress struct {
	mu    sync.Mutex
	Done  int      `json:"done"`
	Total int      `json:"total"`
	Steps []string `json:"steps"`
}

func (p *progress) step(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Done++
	p.Steps = append(p.Steps, fmt.Sprintf(format, args...))
}

func (p *progress) view() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return map[string]any{"done": p.Done, "total": p.Total, "steps": append([]string{}, p.Steps...)}
}

// session reports the caller's workspace.
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(wsCookie)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "NONE"})
		return
	}
	writeJSON(w, http.StatusOK, s.sessionView(c.Value))
}

func (s *Server) sessionView(ws string) map[string]any {
	rec, ok := s.off.Workspace(ws)
	if !ok {
		return map[string]any{"status": "NONE"}
	}
	s.mu.Lock()
	p := s.seeding[ws]
	s.mu.Unlock()
	if rec.Status == wsSeeding && p == nil {
		rec.Status, rec.Error = wsFailed, "seeding was interrupted by a restart"
		_ = s.off.PutWorkspace(rec)
	}
	out := map[string]any{"ws": rec.ID, "status": rec.Status, "created": rec.Created}
	if rec.Error != "" {
		out["error"] = rec.Error
	}
	if p != nil {
		out["progress"] = p.view()
	}
	return out
}

// newSession creates a fresh workspace and seeds it in the background. It
// is also how a visitor resets: the old workspace is simply left behind.
func (s *Server) newSession(w http.ResponseWriter, r *http.Request) {
	if !s.allow(clientAddr(r)) {
		fail(w, http.StatusTooManyRequests, "RATE_LIMITED", "too many new workspaces from this address; try again later")
		return
	}
	ws := newID("v", 6)
	if err := s.off.PutWorkspace(offledger.Workspace{ID: ws, Status: wsSeeding}); err != nil {
		fail(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	p := &progress{Total: seedSteps}
	s.mu.Lock()
	s.seeding[ws] = p
	s.mu.Unlock()
	go func() {
		s.seedSlots <- struct{}{}
		defer func() { <-s.seedSlots }()
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		l := s.lock(ws)
		l.Lock()
		err := s.seed(ctx, ws, p)
		l.Unlock()
		rec := offledger.Workspace{ID: ws, Status: wsReady}
		if err != nil {
			rec.Status, rec.Error = wsFailed, err.Error()
			logf("seed %s: %v", ws, err)
		}
		_ = s.off.PutWorkspace(rec)
		s.mu.Lock()
		delete(s.seeding, ws)
		s.mu.Unlock()
	}()
	http.SetCookie(w, &http.Cookie{Name: wsCookie, Value: ws, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 7 * 24 * 3600})
	writeJSON(w, http.StatusAccepted, map[string]any{"ws": ws, "status": wsSeeding})
}

// ---------------------------------------------------------------------------
// transactions with off-ledger preparation

// txError is a write that did not commit.
type txError struct{ Res fabric.Result }

func (e *txError) Error() string {
	return fmt.Sprintf("%s %s %s %s", e.Res.Fn, e.Res.Outcome, e.Res.Code, e.Res.Detail)
}

// submit runs one write as a cast member, logging anything that did not
// commit, and returns the result.
func (s *Server) submit(ctx context.Context, ws string, m cast.Member, fn string, req map[string]any, transient map[string][]byte) fabric.Result {
	req["ws"] = ws
	res := s.led.Do(ctx, m.Signer, ws, fn, req, transient)
	if !res.OK() {
		rcv, _ := req["receivableId"].(string)
		s.off.LogRejection(offledger.Rejection{WS: ws, Actor: m.ID, Fn: fn, Outcome: res.Outcome, Code: string(res.Code), Detail: res.Detail, TxID: res.TxID, ReceivableID: rcv})
	}
	return res
}

// must is submit that turns anything but COMMITTED into an error.
func (s *Server) must(ctx context.Context, ws, who, fn string, req map[string]any, transient map[string][]byte) (map[string]any, error) {
	m, _ := cast.Get(who)
	res := s.submit(ctx, ws, m, fn, req, transient)
	if !res.OK() {
		return nil, &txError{res}
	}
	var out map[string]any
	_ = json.Unmarshal(res.Payload, &out)
	return out, nil
}

// termsTransient canonicalises private terms (sorted keys) and returns the
// transient map and the hash recorded on the ledger.
func termsTransient(terms map[string]any) (map[string][]byte, string, error) {
	b, err := json.Marshal(terms)
	if err != nil {
		return nil, "", err
	}
	h := sha256.Sum256(b)
	return map[string][]byte{"terms": b}, hex.EncodeToString(h[:]), nil
}

// nameRef stores a participant's identifying data off-ledger.
func (s *Server) nameRef(ws string, m cast.Member) (string, error) {
	f := map[string]string{"name": m.Name, "org": m.Org}
	for k, v := range map[string]string{"gstin": m.GSTIN, "lei": m.LEI, "city": m.City, "sector": m.Sector} {
		if v != "" {
			f[k] = v
		}
	}
	return s.off.PutSubject("participant", f, ws, m.ID)
}

// invoiceRefs stores an invoice's identity and a simulated document
// off-ledger, returning the fingerprint and document digest for the ledger.
func (s *Server) invoiceRefs(ws, supplier, buyer, number string, amt model.Amt, issue, due string) (string, string, error) {
	sup, _ := cast.Get(supplier)
	buy, _ := cast.Get(buyer)
	fy := financialYear(issue)
	fp, err := s.off.PutSubject("invoice", map[string]string{"number": number, "supplierGstin": sup.GSTIN, "financialYear": fy, "buyer": buy.Name},
		ws, sup.GSTIN, number, fy)
	if err != nil {
		return "", "", err
	}
	doc, _ := json.MarshalIndent(map[string]any{
		"simulated": true, "note": "Simulated invoice document; not a real tax invoice.",
		"invoiceNo": number, "financialYear": fy, "issueDate": issue, "dueDate": due,
		"supplier": map[string]string{"name": sup.Name, "gstin": sup.GSTIN, "city": sup.City},
		"buyer":    map[string]string{"name": buy.Name, "gstin": buy.GSTIN, "city": buy.City},
		"currency": amt.Ccy, "amountMinor": amt.Value,
	}, "", "  ")
	dd, err := s.off.PutDocument(doc)
	return fp, dd, err
}

// financialYear is the Indian financial year (April-March) of a date.
func financialYear(date string) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return "unknown"
	}
	y := t.Year()
	if t.Month() < time.April {
		y--
	}
	return fmt.Sprintf("%d-%02d", y, (y+1)%100)
}

func day(offset int) string { return time.Now().UTC().AddDate(0, 0, offset).Format(time.DateOnly) }

func stamp(d time.Duration) string { return time.Now().UTC().Add(d).Format(time.RFC3339) }

// parallel runs fs concurrently and returns the first error.
func parallel(fs ...func() error) error {
	errs := make([]error, len(fs))
	var wg sync.WaitGroup
	for i, f := range fs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = f() }()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// seeding

// invoiceSpec is one seeded invoice.
type invoiceSpec struct {
	key, supplier, buyer, number string
	amt                          model.Amt
	issue, due, export           int // day offsets from today
	accept                       bool
	consents                     map[string][]model.ClaimType
	then                         func(ctx context.Context, ws, id string) error
}

const seedSteps = 4 + 6 + 3 + 7 // bootstraps, registrations, setup, invoices

var allPurposes = []model.ClaimType{model.ClaimFinancing, model.ClaimPledge}

// seed builds a workspace's starting world: four org administrators, the
// other participants, configuration, a reference rate, a guarantee, and a
// domestic and export portfolio with some history.
func (s *Server) seed(ctx context.Context, ws string, p *progress) error {
	// 1. One administrator per organisation, in parallel.
	var boots []func() error
	for _, m := range cast.All {
		if !m.Admin {
			continue
		}
		boots = append(boots, func() error {
			ref, err := s.nameRef(ws, m)
			if err != nil {
				return err
			}
			if _, err := s.must(ctx, ws, m.ID, "Bootstrap", map[string]any{"participantId": m.ID, "role": m.Role, "nameRef": ref}, nil); err != nil {
				return err
			}
			p.step("%s bootstrapped %s", m.Short, cast.OrgName(m.MSP))
			return nil
		})
	}
	if err := parallel(boots...); err != nil {
		return err
	}

	// 2. Each administrator registers its org's other members.
	var regs []func() error
	for _, m := range cast.All {
		if m.Admin {
			continue
		}
		regs = append(regs, func() error {
			ref, err := s.nameRef(ws, m)
			if err != nil {
				return err
			}
			pem, err := s.led.IdentityBytes(m.Signer)
			if err != nil {
				return err
			}
			h := sha256.Sum256(pem)
			if _, err := s.must(ctx, ws, m.RegisteredBy, "RegisterParticipant", map[string]any{
				"participantId": m.ID, "role": m.Role, "admin": false, "nameRef": ref,
				"identityKey": m.MSP + ":" + hex.EncodeToString(h[:]),
			}, nil); err != nil {
				return err
			}
			p.step("%s registered %s", m.RegisteredBy, m.Short)
			return nil
		})
	}
	if err := parallel(regs...); err != nil {
		return err
	}

	// 3. Configuration, the USD reference rate, and a guarantee for the MSME.
	var gteID string
	if err := parallel(
		func() error {
			_, err := s.must(ctx, ws, "ops", "SetConfig", map[string]any{"reservationTtlSeconds": 600, "maxOpenReservations": 5, "rateMaxAgeSeconds": 30 * 24 * 3600}, nil)
			p.step("Operations set reservation lifetime 10 min, 5 open reservations, rate age 30 days")
			return err
		},
		func() error {
			_, err := s.must(ctx, ws, "rates", "PublishRate", map[string]any{"ccy": "USD", "rateMicros": USDRateMicros, "asOf": stamp(-time.Minute)}, nil)
			p.step("Rate desk attested USD/INR 83.25")
			return err
		},
		func() error {
			out, err := s.must(ctx, ws, "guarantor", "IssueGuarantee", map[string]any{
				"msme": "msme", "beneficiary": "bankA", "amt": model.Amt{Ccy: "INR", Value: 10 * lakh},
				"maxRatioBps": 7500, "expiresAt": stamp(180 * 24 * time.Hour), "transferable": true}, nil)
			if err == nil {
				gteID, _ = out["id"].(string)
				p.step("Guarantor A issued ₹10,00,000 of cover for Supplier A, payable to BankA")
			}
			return err
		},
	); err != nil {
		return err
	}

	terms := func(rate string, tenor int) map[string]any {
		return map[string]any{"simulated": true, "ratePctPa": rate, "tenorDays": tenor, "processingFeeBps": 25}
	}
	both := map[string][]model.ClaimType{"bankA": allPurposes, "bankB": allPurposes}
	fx := []model.ClaimType{model.ClaimFinancing, model.ClaimPledge, model.ClaimHedge}

	specs := []invoiceSpec{
		{key: "K1", supplier: "msme", buyer: "buyer", number: "SA/2026/0101", amt: model.Amt{Ccy: "INR", Value: 12 * lakh}, issue: -10, due: 50, accept: true, consents: both,
			then: func(ctx context.Context, ws, id string) error {
				rsv, err := s.must(ctx, ws, "bankA", "ReserveFinancing", map[string]any{"receivableId": id, "amount": 5 * lakh}, nil)
				if err != nil {
					return err
				}
				tr, th, _ := termsTransient(terms("11.25", 60))
				cl, err := s.must(ctx, ws, "bankA", "CommitReservation", map[string]any{"claimId": rsv["id"], "amount": 5 * lakh, "termsHash": th}, tr)
				if err != nil {
					return err
				}
				_, err = s.must(ctx, ws, "bankA", "AttachCover", map[string]any{"claimId": cl["id"], "guaranteeId": gteID, "amount": 3 * lakh}, nil)
				return err
			}},
		{key: "K2", supplier: "msme", buyer: "buyer", number: "SA/2026/0102", amt: model.Amt{Ccy: "INR", Value: 8 * lakh}, issue: -6, due: 40, accept: true, consents: both,
			then: func(ctx context.Context, ws, id string) error {
				tr, th, _ := termsTransient(map[string]any{"simulated": true, "facility": "working-capital line", "advanceRatePct": "70", "reviewMonths": 12})
				_, err := s.must(ctx, ws, "bankB", "PledgeReceivable", map[string]any{"receivableId": id, "amount": 3 * lakh, "termsHash": th}, tr)
				return err
			}},
		{key: "K3", supplier: "msme", buyer: "buyer2", number: "SA/2026/0103", amt: model.Amt{Ccy: "INR", Value: 6 * lakh}, issue: -5, due: 55, accept: true, consents: both},
		{key: "K4", supplier: "msme", buyer: "buyer2", number: "SA/2026/0071", amt: model.Amt{Ccy: "INR", Value: 2 * lakh}, issue: -80, due: 5, accept: true,
			then: func(ctx context.Context, ws, id string) error {
				ref, refHash, err := s.reference(string(model.SourceDomesticTransfer), "")
				if err != nil {
					return err
				}
				_ = ref
				ev, err := s.must(ctx, ws, "buyer2", "ReportPayment", map[string]any{"receivableId": id, "payee": "msme",
					"amt": model.Amt{Ccy: "INR", Value: 2 * lakh}, "source": model.SourceDomesticTransfer, "refHash": refHash}, nil)
				if err != nil {
					return err
				}
				_, err = s.must(ctx, ws, "msme", "ConfirmPayment", map[string]any{"evidenceId": ev["id"]}, nil)
				return err
			}},
		{key: "K5", supplier: "msme", buyer: "buyer2", number: "SA/2026/0104", amt: model.Amt{Ccy: "INR", Value: 3 * lakh}, issue: -2, due: 60},
		{key: "K6", supplier: "msme", buyer: "usbuyer", number: "SA/EXP/2026/007", amt: model.Amt{Ccy: "USD", Value: 20_000 * usd}, issue: -20, due: 70, export: -18, accept: true,
			consents: map[string][]model.ClaimType{"bankA": fx, "bankB": {model.ClaimFinancing, model.ClaimHedge}},
			then: func(ctx context.Context, ws, id string) error {
				tr, th, _ := termsTransient(map[string]any{"simulated": true, "product": "FX forward", "forwardRate": "83.95", "settlementDays": 90})
				_, err := s.must(ctx, ws, "bankA", "BookHedge", map[string]any{"receivableId": id, "amount": 8_000 * usd, "termsHash": th}, tr)
				return err
			}},
		{key: "N1", supplier: "exporter", buyer: "usbuyer", number: "SB/EXP/2026/031", amt: model.Amt{Ccy: "USD", Value: 30_000 * usd}, issue: -15, due: 75, export: -14, accept: true,
			consents: map[string][]model.ClaimType{"bankA": fx, "bankB": fx}},
	}
	var chains []func() error
	for _, sp := range specs {
		chains = append(chains, func() error {
			id, err := s.invoice(ctx, ws, sp)
			if err != nil {
				return fmt.Errorf("%s: %w", sp.key, err)
			}
			p.step("Invoice %s (%s) ready", sp.number, id)
			return nil
		})
	}
	return parallel(chains...)
}

// invoice registers, accepts and consents one invoice, then runs its extra
// steps, returning its receivable ID.
func (s *Server) invoice(ctx context.Context, ws string, sp invoiceSpec) (string, error) {
	issue, due := day(sp.issue), day(sp.due)
	fp, dd, err := s.invoiceRefs(ws, sp.supplier, sp.buyer, sp.number, sp.amt, issue, due)
	if err != nil {
		return "", err
	}
	req := map[string]any{"fingerprint": fp, "buyer": sp.buyer, "amt": sp.amt, "issueDate": issue, "dueDate": due, "docDigest": dd}
	if sp.amt.Ccy != model.INR {
		req["exportDate"] = day(sp.export)
	}
	out, err := s.must(ctx, ws, sp.supplier, "RegisterReceivable", req, nil)
	if err != nil {
		return "", err
	}
	id, _ := out["id"].(string)
	if !sp.accept {
		return id, nil
	}
	if _, err := s.must(ctx, ws, sp.buyer, "AcceptReceivable", map[string]any{"receivableId": id}, nil); err != nil {
		return id, err
	}
	for _, lender := range []string{"bankA", "bankB"} {
		ps, ok := sp.consents[lender]
		if !ok {
			continue
		}
		if _, err := s.must(ctx, ws, sp.supplier, "GrantConsent", map[string]any{"receivableId": id, "lender": lender, "purposes": ps, "expiresAt": stamp(90 * 24 * time.Hour)}, nil); err != nil {
			return id, err
		}
	}
	if sp.then != nil {
		return id, sp.then(ctx, ws, id)
	}
	return id, nil
}

// reference issues (or reuses) a simulated rail reference and returns it
// with its keyed hash for the ledger.
func (s *Server) reference(source, ref string) (string, string, error) {
	src, ok := offledger.Sources[source]
	if !ok {
		return "", "", fmt.Errorf("%w: unknown evidence source %q", codes.Of(codes.BadRequest), source)
	}
	if ref == "" {
		ref = src.NewReference()
	}
	h, err := s.off.PutReference(source, ref)
	return ref, h, err
}
