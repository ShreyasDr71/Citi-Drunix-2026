package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/ledger"
	"capitaljaal/chaincode/memledger"
	"capitaljaal/chaincode/model"
)

// The test world: four organisations on one channel, as on the network.
//
//	ops       NetworkMSP  OPERATOR (admin)
//	guarantor NetworkMSP  GUARANTOR          a credit guarantee fund
//	msme      TradeMSP    SUPPLIER (admin)   a Pune auto-components maker
//	buyer     TradeMSP    BUYER              its Indian buyer
//	bankA     BankAMSP    LENDER (admin)
//	bankB     BankBMSP    LENDER (admin)

const ws = "w1"

var t0 = time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)

// ₹9 L invoice; ₹6 L and ₹5 L asks, in paise.
const (
	lakh   = 100_000 * 100
	inv9L  = 9 * lakh
	ask6L  = 6 * lakh
	ask5L  = 5 * lakh
	dueDay = "2026-12-30"
)

type user struct {
	msp  string
	cert []byte
}

type world struct {
	t      *testing.T
	l      *memledger.Ledger
	now    time.Time
	users  map[string]user
	claims map[string]bool // every claim ID seen, for the invariant
	rcvs   map[string]bool
	gtes   map[string]bool
	fpSeq  int
	refSeq int
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{
		t: t,
		l: memledger.New(map[string][]string{
			"bankATerms": {"BankAMSP", "TradeMSP"},
			"bankBTerms": {"BankBMSP", "TradeMSP"},
		}),
		now:    t0,
		users:  map[string]user{},
		claims: map[string]bool{},
		rcvs:   map[string]bool{},
		gtes:   map[string]bool{},
	}
	w.bootstrap("ops", "NetworkMSP", model.RoleOperator)
	w.bootstrap("msme", "TradeMSP", model.RoleSupplier)
	w.bootstrap("bankA", "BankAMSP", model.RoleLender)
	w.bootstrap("bankB", "BankBMSP", model.RoleLender)
	w.register("msme", "buyer", "TradeMSP", model.RoleBuyer, false)
	w.register("ops", "guarantor", "NetworkMSP", model.RoleGuarantor, false)
	return w
}

func (w *world) addUser(name, msp string) user {
	u := user{msp: msp, cert: []byte("cert-" + name)}
	w.users[name] = u
	return u
}

func (w *world) bootstrap(name, msp string, role model.Role) {
	w.addUser(name, msp)
	w.must(name, "Bootstrap", obj{"participantId": name, "role": role})
}

func (w *world) register(admin, name, msp string, role model.Role, isAdmin bool) {
	u := w.addUser(name, msp)
	w.must(admin, "RegisterParticipant", obj{
		"participantId": name, "role": role, "admin": isAdmin, "identityKey": identityKey(u),
	})
}

func identityKey(u user) string {
	h := sha256.Sum256(u.cert)
	return ledger.Identity{MSPID: u.msp, CertHash: hex.EncodeToString(h[:])}.Key()
}

type obj = map[string]any

func (w *world) caller(name string, transient map[string][]byte) memledger.Caller {
	u, ok := w.users[name]
	if !ok {
		w.t.Fatalf("no user %s", name)
	}
	return memledger.Caller{MSPID: u.msp, Cert: u.cert, At: w.now, Transient: transient}
}

func args(req obj) string {
	if _, ok := req["ws"]; !ok {
		req["ws"] = ws
	}
	b, _ := json.Marshal(req)
	return string(b)
}

// do submits fn and returns the outcome.
func (w *world) do(name, fn string, req obj) memledger.Outcome {
	return w.doT(name, fn, req, nil)
}

func (w *world) doT(name, fn string, req obj, transient map[string][]byte) memledger.Outcome {
	w.t.Helper()
	o, err := w.l.Submit(w.caller(name, transient), Invoke, fn, args(req))
	if err != nil {
		w.t.Fatal(err)
	}
	if o.Committed() {
		w.afterCommit(fn, o)
	}
	return o
}

// must submits fn, requires it to commit, and returns the result.
func (w *world) must(name, fn string, req obj) map[string]any {
	w.t.Helper()
	return w.mustT(name, fn, req, nil)
}

func (w *world) mustT(name, fn string, req obj, transient map[string][]byte) map[string]any {
	w.t.Helper()
	o := w.doT(name, fn, req, transient)
	if !o.Committed() {
		w.t.Fatalf("%s by %s: want committed, got %s (%v)", fn, name, o.Code(), o.Rejected)
	}
	var out map[string]any
	if err := json.Unmarshal(o.Payload, &out); err != nil {
		w.t.Fatalf("%s result: %v", fn, err)
	}
	return out
}

// refused requires fn to be refused at endorsement with code.
func (w *world) refused(code codes.Code, name, fn string, req obj) {
	w.t.Helper()
	w.refusedT(code, name, fn, req, nil)
}

func (w *world) refusedT(code codes.Code, name, fn string, req obj, transient map[string][]byte) {
	w.t.Helper()
	h0 := w.l.Height()
	o := w.doT(name, fn, req, transient)
	if o.Rejected == nil || o.Rejected.Code != code {
		w.t.Fatalf("%s by %s: want %s, got %q (%v)", fn, name, code, o.Code(), o.Rejected)
	}
	if w.l.Height() != h0 {
		w.t.Fatalf("%s: a refused proposal reached the orderer", fn)
	}
}

// query evaluates a read-only function without ordering it.
func (w *world) query(name, fn string, req obj) (map[string]any, *codes.Error) {
	w.t.Helper()
	_, o := w.l.Simulate(w.caller(name, nil), Invoke, fn, args(req))
	if o.Rejected != nil {
		return nil, o.Rejected
	}
	var out map[string]any
	if err := json.Unmarshal(o.Payload, &out); err != nil {
		w.t.Fatalf("%s result: %v", fn, err)
	}
	return out, nil
}

// afterCommit checks the audit guarantee (B15) and the bucket invariant on
// every committed transaction.
func (w *world) afterCommit(fn string, o memledger.Outcome) {
	w.t.Helper()
	evs := w.l.Events()
	if len(evs) == 0 || evs[len(evs)-1].TxID != o.TxID {
		w.t.Fatalf("%s committed without its audit event", fn)
	}
	ev := evs[len(evs)-1]
	if ev.Name != model.AuditEventName {
		w.t.Fatalf("%s emitted %q", fn, ev.Name)
	}
	var ae model.AuditEvent
	if err := json.Unmarshal(ev.Payload, &ae); err != nil {
		w.t.Fatalf("%s audit: %v", fn, err)
	}
	if ae.Fn != fn || ae.TxID != o.TxID || ae.ActorMSP == "" || ae.Actor == "" || len(ae.Changes) == 0 || ae.Doc != model.DocAudit {
		w.t.Fatalf("%s audit incomplete: %+v", fn, ae)
	}
	// State comes back normalised (Drunix finding 2): compare decoded.
	var stored model.AuditEvent
	if err := json.Unmarshal(w.l.Committed(model.AuditKey(ae.WS, o.TxID)), &stored); err != nil || !reflect.DeepEqual(stored, ae) {
		w.t.Fatalf("%s audit record in state %+v differs from event %+v (%v)", fn, stored, ae, err)
	}
	for _, ch := range ae.Changes {
		if ch.Action == "PUT_PRIVATE" {
			continue
		}
		var b model.Base
		if err := json.Unmarshal(w.l.Committed(ch.Key), &b); err != nil {
			w.t.Fatalf("%s audit names %s, not committed: %v", fn, ch.Key, err)
		}
		if b.Version != ch.Version || b.UpdatedTx != o.TxID {
			w.t.Fatalf("%s audit for %s says v%d, ledger has v%d by %s", fn, ch.Key, ch.Version, b.Version, b.UpdatedTx)
		}
		switch b.Doc {
		case model.DocClaim:
			w.claims[b.ID] = true
		case model.DocReceivable:
			w.rcvs[b.ID] = true
		case model.DocGuarantee:
			w.gtes[b.ID] = true
		}
	}
	w.checkInvariant()
}

// checkInvariant is the one rule, checked from the claims' side after every
// commit: every bucket's Claimed is exactly the sum of the Outstanding of
// the open claims drawing on it, and never above its capacity. Also:
//   - an invoice's open-claim index and reservation count match its claims;
//   - a paid invoice has no open claims;
//   - cover and its financing claim point at each other, are open together,
//     have the same holder, and the cover is within the guarantee's ratio.
func (w *world) checkInvariant() {
	w.t.Helper()
	eligible := map[string]int64{}
	fx := map[string]int64{}
	cover := map[string]int64{}
	index := map[string]map[string]bool{}
	reserved := map[string]int{}
	for id := range w.claims {
		cl := w.claim(id)
		if cl.Outstanding < 0 || cl.Outstanding > cl.Amt.Value {
			w.t.Fatalf("claim %s outstanding %d of %d", id, cl.Outstanding, cl.Amt.Value)
		}
		if !cl.Status.Open() {
			continue
		}
		switch cl.Bucket {
		case model.BucketEligible:
			eligible[cl.UnderlyingID] += cl.Outstanding
		case model.BucketFXExposure:
			fx[cl.UnderlyingID] += cl.Outstanding
		case model.BucketCover:
			cover[cl.UnderlyingID] += cl.Outstanding
		}
		if cl.Bucket != model.BucketCover {
			if index[cl.ReceivableID] == nil {
				index[cl.ReceivableID] = map[string]bool{}
			}
			index[cl.ReceivableID][id] = true
		}
		if cl.Status == model.ClaimReserved {
			reserved[cl.ReceivableID]++
		}
		if cl.Type == model.ClaimFinancing && cl.CoverClaimID != "" {
			cov := w.claim(cl.CoverClaimID)
			g := w.guarantee(cov.UnderlyingID)
			if !cov.Status.Open() || cov.CoversClaimID != id || cov.Holder != cl.Holder || cov.HolderMSP != cl.HolderMSP {
				w.t.Fatalf("claim %s and its cover %s disagree: %+v", id, cov.ID, cov)
			}
			if !withinRatio(cov.Outstanding, cl.Outstanding, g.MaxRatioBps) {
				w.t.Fatalf("cover %s of %d exceeds %d bps of %d", cov.ID, cov.Outstanding, g.MaxRatioBps, cl.Outstanding)
			}
		}
		if cl.Type == model.ClaimCover {
			if fin := w.claim(cl.CoversClaimID); !fin.Status.Open() || fin.CoverClaimID != id {
				w.t.Fatalf("cover %s backs %s, which is %s with cover %q", id, fin.ID, fin.Status, fin.CoverClaimID)
			}
		}
	}
	for id := range w.rcvs {
		r := w.receivable(id)
		checkBucket(w.t, "eligible value of "+id, r.Eligible.Capacity, r.Eligible.Claimed, eligible[id])
		if r.FXExposure != nil {
			checkBucket(w.t, "FX exposure of "+id, r.FXExposure.Capacity, r.FXExposure.Claimed, fx[id])
		}
		if r.OpenReservations != reserved[id] {
			w.t.Fatalf("invoice %s counts %d open reservations, has %d", id, r.OpenReservations, reserved[id])
		}
		if len(r.OpenClaims) != len(index[id]) {
			w.t.Fatalf("invoice %s indexes %v, open claims are %v", id, r.OpenClaims, index[id])
		}
		for _, c := range r.OpenClaims {
			if !index[id][c] {
				w.t.Fatalf("invoice %s indexes %s, which is not open on it", id, c)
			}
		}
		if r.Status == model.RcvPaid && len(index[id]) > 0 {
			w.t.Fatalf("paid invoice %s still has open claims %v", id, index[id])
		}
	}
	for id := range w.gtes {
		g := w.guarantee(id)
		checkBucket(w.t, "cover of "+id, g.Cover.Capacity, g.Cover.Claimed, cover[id])
	}
}

func checkBucket(t *testing.T, what string, capacity, claimed, sum int64) {
	t.Helper()
	if claimed != sum || claimed > capacity || claimed < 0 {
		t.Fatalf("invariant broken on %s: capacity %d, claimed %d, open claims sum %d", what, capacity, claimed, sum)
	}
}

func (w *world) receivable(id string) model.Receivable {
	w.t.Helper()
	var r model.Receivable
	if err := json.Unmarshal(w.l.Committed(model.ReceivableKey(ws, id)), &r); err != nil {
		w.t.Fatalf("receivable %s: %v", id, err)
	}
	return r
}

func (w *world) claim(id string) model.Claim {
	w.t.Helper()
	var c model.Claim
	if err := json.Unmarshal(w.l.Committed(model.ClaimKey(ws, id)), &c); err != nil {
		w.t.Fatalf("claim %s: %v", id, err)
	}
	return c
}

func (w *world) guarantee(id string) model.Guarantee {
	w.t.Helper()
	var g model.Guarantee
	if err := json.Unmarshal(w.l.Committed(model.GuaranteeKey(ws, id)), &g); err != nil {
		w.t.Fatalf("guarantee %s: %v", id, err)
	}
	return g
}

func (w *world) evidence(id string) model.PaymentEvidence {
	w.t.Helper()
	var e model.PaymentEvidence
	if err := json.Unmarshal(w.l.Committed(model.EvidenceKey(ws, id)), &e); err != nil {
		w.t.Fatalf("evidence %s: %v", id, err)
	}
	return e
}

// guaranteeReq is a guarantee from "guarantor" for "msme" to beneficiary.
func (w *world) guaranteeReq(beneficiary string, cover, ratioBps int64, transferable bool) obj {
	return obj{
		"msme": "msme", "beneficiary": beneficiary,
		"amt": obj{"ccy": "INR", "value": cover}, "maxRatioBps": ratioBps,
		"expiresAt": model.Stamp(w.now.Add(60 * 24 * time.Hour)), "transferable": transferable,
	}
}

func (w *world) issueGuarantee(beneficiary string, cover, ratioBps int64, transferable bool) string {
	w.t.Helper()
	return w.must("guarantor", "IssueGuarantee", w.guaranteeReq(beneficiary, cover, ratioBps, transferable))["id"].(string)
}

func (w *world) attachCover(holder, claim, guarantee string, amount int64) string {
	w.t.Helper()
	return w.must(holder, "AttachCover", obj{"claimId": claim, "guaranteeId": guarantee, "amount": amount})["id"].(string)
}

// paymentReq is the buyer's full-value report with a fresh reference: a
// domestic transfer for an INR invoice, a cross-border UETR otherwise.
func (w *world) paymentReq(rcv, payee string) obj {
	w.refSeq++
	r := w.receivable(rcv)
	src := model.SourceDomesticTransfer
	if r.IsForeign() {
		src = model.SourceCrossBorderUETR
	}
	return obj{
		"receivableId": rcv, "payee": payee,
		"amt":    obj{"ccy": r.Amt.Ccy, "value": r.Amt.Value},
		"source": src, "refHash": digest(fmt.Sprintf("utr-%d", w.refSeq)),
	}
}

// US$ amounts in cents; the reference rate in micros.
const (
	usd     = 100
	usdRate = 83_250_000 // 83.25 INR per USD
)

// publishRate attests ccy/INR as of now, registering the Network org's
// rate publisher on first use.
func (w *world) publishRate(ccy string, micros int64) {
	w.t.Helper()
	if _, ok := w.users["rates"]; !ok {
		w.register("ops", "rates", "NetworkMSP", model.RoleRatePublisher, false)
	}
	w.must("rates", "PublishRate", obj{"ccy": ccy, "rateMicros": micros, "asOf": model.Stamp(w.now)})
}

// usdInvoiceReq is a fresh export invoice registration request.
func (w *world) usdInvoiceReq(value int64) obj {
	req := w.invoiceReq(value)
	req["amt"] = obj{"ccy": "USD", "value": value}
	req["exportDate"] = "2026-11-02"
	return req
}

// usdInvoice registers and accepts an export invoice, consenting to each
// named lender for financing and hedging. A USD rate must be attested.
func (w *world) usdInvoice(value int64, lenders ...string) string {
	w.t.Helper()
	id := w.must("msme", "RegisterReceivable", w.usdInvoiceReq(value))["id"].(string)
	w.must("buyer", "AcceptReceivable", obj{"receivableId": id})
	for _, l := range lenders {
		w.consent(id, l, model.ClaimFinancing, model.ClaimHedge)
	}
	return id
}

func (w *world) hedge(lender, rcv string, amount int64) string {
	w.t.Helper()
	return w.must(lender, "BookHedge", obj{"receivableId": rcv, "amount": amount})["id"].(string)
}

func (w *world) reportPayment(rcv, payee string) string {
	w.t.Helper()
	return w.must("buyer", "ReportPayment", w.paymentReq(rcv, payee))["id"].(string)
}

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// invoiceReq is a fresh domestic invoice registration request.
func (w *world) invoiceReq(value int64) obj {
	w.fpSeq++
	return obj{
		"fingerprint": digest(fmt.Sprintf("fp-%d", w.fpSeq)),
		"buyer":       "buyer",
		"amt":         obj{"ccy": "INR", "value": value},
		"issueDate":   "2026-11-01",
		"dueDate":     dueDay,
		"docDigest":   digest(fmt.Sprintf("doc-%d", w.fpSeq)),
	}
}

// acceptedInvoice registers and accepts a ₹9 L invoice, consenting to
// each named lender for financing.
func (w *world) acceptedInvoice(lenders ...string) string {
	w.t.Helper()
	id := w.must("msme", "RegisterReceivable", w.invoiceReq(inv9L))["id"].(string)
	w.must("buyer", "AcceptReceivable", obj{"receivableId": id})
	for _, l := range lenders {
		w.consent(id, l, model.ClaimFinancing)
	}
	return id
}

func (w *world) consent(rcv, lender string, purposes ...model.ClaimType) {
	w.t.Helper()
	w.must("msme", "GrantConsent", obj{
		"receivableId": rcv, "lender": lender, "purposes": purposes,
		"expiresAt": model.Stamp(w.now.Add(90 * 24 * time.Hour)),
	})
}

func (w *world) reserve(lender, rcv string, amount int64) string {
	w.t.Helper()
	return w.must(lender, "ReserveFinancing", obj{"receivableId": rcv, "amount": amount})["id"].(string)
}

// active reserves and commits a financing claim.
func (w *world) active(lender, rcv string, amount int64) string {
	w.t.Helper()
	id := w.reserve(lender, rcv, amount)
	w.must(lender, "CommitReservation", obj{"claimId": id, "amount": amount})
	return id
}
