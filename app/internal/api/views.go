package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"capitaljaal/app/internal/cast"
	"capitaljaal/app/internal/risk"
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// world is a workspace as one organisation's own database holds it.
type world struct {
	MSP          string
	Block        uint64
	Participants []model.Participant
	Receivables  []model.Receivable
	Claims       []model.Claim
	Guarantees   []model.Guarantee
	Evidence     []model.PaymentEvidence
	Consents     []model.Consent
	Rates        []model.RateFix
	Config       *model.Config
}

func (s *Server) load(ctx context.Context, msp, ws string) (*world, error) {
	rows, err := s.db.All(ctx, msp, ws)
	if err != nil {
		return nil, err
	}
	wd := &world{MSP: msp}
	for _, r := range rows {
		wd.Block = max(wd.Block, r.Block)
		var b model.Base
		if json.Unmarshal(r.Value, &b) != nil {
			continue
		}
		dec := func(v any) { _ = json.Unmarshal(r.Value, v) }
		switch b.Doc {
		case model.DocParticipant:
			var x model.Participant
			dec(&x)
			wd.Participants = append(wd.Participants, x)
		case model.DocReceivable:
			var x model.Receivable
			dec(&x)
			wd.Receivables = append(wd.Receivables, x)
		case model.DocClaim:
			var x model.Claim
			dec(&x)
			wd.Claims = append(wd.Claims, x)
		case model.DocGuarantee:
			var x model.Guarantee
			dec(&x)
			wd.Guarantees = append(wd.Guarantees, x)
		case model.DocEvidence:
			var x model.PaymentEvidence
			dec(&x)
			wd.Evidence = append(wd.Evidence, x)
		case model.DocConsent:
			var x model.Consent
			dec(&x)
			wd.Consents = append(wd.Consents, x)
		case model.DocRateFix:
			var x model.RateFix
			dec(&x)
			wd.Rates = append(wd.Rates, x)
		case model.DocConfig:
			var x model.Config
			dec(&x)
			wd.Config = &x
		}
	}
	return wd, nil
}

// ---------------------------------------------------------------------------
// need-to-know (L1, L11)
//
// Every organisation's node stores the shared world state; that is what a
// shared ledger is. What a participant is shown is filtered here, and the
// chaincode's own Read* queries enforce the same rules. Pricing never
// reaches shared state at all: it lives in private collections (B13).

type viewer struct {
	cast.Member
	w *world
}

func (v viewer) isLender() bool { return v.Role == model.RoleLender }

func (v viewer) seesReceivable(r model.Receivable) bool {
	switch v.Role {
	case model.RoleSupplier:
		return r.Supplier == v.ID
	case model.RoleBuyer:
		return r.Buyer == v.ID
	case model.RoleLender:
		for _, c := range v.w.Consents {
			if c.ReceivableID == r.ID && c.Lender == v.ID {
				return true
			}
		}
		for _, c := range v.w.Claims {
			if c.ReceivableID == r.ID && c.Holder == v.ID {
				return true
			}
		}
	case model.RoleGuarantor:
		for _, c := range v.w.Claims {
			if c.Type == model.ClaimCover && c.ReceivableID == r.ID && v.guarantor(c.UnderlyingID) {
				return true
			}
		}
	}
	return false
}

func (v viewer) guarantor(gteID string) bool {
	for _, g := range v.w.Guarantees {
		if g.ID == gteID && g.Guarantor == v.ID {
			return true
		}
	}
	return false
}

func (v viewer) supplierOf(rcvID string) bool {
	for _, r := range v.w.Receivables {
		if r.ID == rcvID {
			return r.Supplier == v.ID
		}
	}
	return false
}

func (v viewer) seesClaim(c model.Claim) bool {
	switch v.Role {
	case model.RoleSupplier:
		return v.supplierOf(c.ReceivableID)
	case model.RoleLender:
		return c.Holder == v.ID
	case model.RoleGuarantor:
		return c.Type == model.ClaimCover && v.guarantor(c.UnderlyingID)
	}
	return false
}

// otherLender reports whether id is a lender other than the viewer, whose
// identity a lender must not see.
func (v viewer) otherLender(id string) bool {
	if !v.isLender() || id == v.ID {
		return false
	}
	m, ok := cast.Get(id)
	return ok && m.Role == model.RoleLender
}

type participantView struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Role   model.Role `json:"role"`
	MSP    string     `json:"msp"`
	Org    string     `json:"org"`
	Admin  bool       `json:"admin"`
	Erased bool       `json:"erased,omitempty"`
	// NameRef is the fingerprint on the ledger.
	NameRef string `json:"nameRef"`
}

type receivableView struct {
	model.Receivable
	Available   int64  `json:"available"`
	FXAvailable *int64 `json:"fxAvailable,omitempty"`
	// PayTo is whom the buyer must pay: the financier(s) or the supplier.
	PayTo []string `json:"payTo,omitempty"`
	// Financed, Pledged, Hedged and Reserved are totals across all lenders.
	Financed  int64  `json:"financed"`
	Reserved  int64  `json:"reserved"`
	Pledged   int64  `json:"pledged"`
	Hedged    int64  `json:"hedged"`
	InvoiceNo string `json:"invoiceNo,omitempty"`
}

type snapshotView struct {
	WS           string                  `json:"ws"`
	Viewer       cast.Member             `json:"viewer"`
	ViewOrg      string                  `json:"viewOrg"`
	Block        uint64                  `json:"block"`
	Participants []participantView       `json:"participants"`
	Receivables  []receivableView        `json:"receivables"`
	Claims       []model.Claim           `json:"claims"`
	Guarantees   []model.Guarantee       `json:"guarantees"`
	Evidence     []model.PaymentEvidence `json:"evidence"`
	Consents     []model.Consent         `json:"consents"`
	Rates        []model.RateFix         `json:"rates"`
	Config       *model.Config           `json:"config,omitempty"`
	Counts       map[string]int          `json:"counts"`
	Note         string                  `json:"note"`
}

func (s *Server) viewerFor(w http.ResponseWriter, r *http.Request) (string, viewer, bool) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return "", viewer{}, false
	}
	m, ok := member(w, r.URL.Query().Get("as"))
	if !ok {
		return "", viewer{}, false
	}
	wd, err := s.load(r.Context(), m.MSP, ws)
	if err != nil {
		fail(w, http.StatusBadGateway, "STATE_UNAVAILABLE", m.MSP+" state database: "+err.Error())
		return "", viewer{}, false
	}
	return ws, viewer{Member: m, w: wd}, true
}

func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	ws, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.snapshotFor(ws, v))
}

func (s *Server) snapshotFor(ws string, v viewer) snapshotView {
	wd := v.w
	out := snapshotView{WS: ws, Viewer: v.Member, ViewOrg: wd.MSP, Block: wd.Block, Rates: wd.Rates, Config: wd.Config,
		Participants: []participantView{}, Receivables: []receivableView{}, Claims: []model.Claim{}, Guarantees: []model.Guarantee{},
		Evidence: []model.PaymentEvidence{}, Consents: []model.Consent{}, Counts: map[string]int{},
		Note: "Read from " + cast.OrgName(wd.MSP) + "'s own state database. Every node stores the shared state; this view shows only what " + v.Short + " needs to know. Pricing is in private collections, never in shared state."}
	if out.Rates == nil {
		out.Rates = []model.RateFix{}
	}
	for _, p := range wd.Participants {
		pv := participantView{ID: p.ID, Role: p.Role, MSP: p.MSPID, Org: cast.OrgName(p.MSPID), Admin: p.Admin, NameRef: p.NameRef}
		if sub, ok := s.off.Subject(p.NameRef); ok {
			pv.Name = sub.Fields["name"]
		} else {
			pv.Name, pv.Erased = "(erased)", true
		}
		if v.otherLender(p.ID) {
			pv.ID, pv.Name, pv.NameRef, pv.MSP, pv.Org = "", "Another lender", "", "", ""
		}
		out.Participants = append(out.Participants, pv)
	}
	for _, r := range wd.Receivables {
		out.Counts["receivables"]++
		out.Counts["receivables:"+string(r.Status)]++
		if !v.seesReceivable(r) {
			continue
		}
		rv := receivableView{Receivable: r, Available: r.Eligible.Available()}
		if r.FXExposure != nil {
			a := r.FXExposure.Available()
			rv.FXAvailable = &a
		}
		if sub, ok := s.off.Subject(r.Fingerprint); ok && (v.Role == model.RoleSupplier || v.Role == model.RoleBuyer) {
			rv.InvoiceNo = sub.Fields["number"]
		}
		fin := map[string]bool{}
		for _, c := range wd.Claims {
			if c.ReceivableID != r.ID || !c.Status.Open() {
				continue
			}
			switch {
			case c.Type == model.ClaimFinancing && c.Status == model.ClaimActive:
				rv.Financed += c.Outstanding
				fin[c.Holder] = true
			case c.Type == model.ClaimFinancing:
				rv.Reserved += c.Outstanding
			case c.Type == model.ClaimPledge:
				rv.Pledged += c.Outstanding
			case c.Type == model.ClaimHedge:
				rv.Hedged += c.Outstanding
			}
		}
		if v.Role == model.RoleBuyer || v.Role == model.RoleSupplier {
			for h := range fin {
				rv.PayTo = append(rv.PayTo, h)
			}
			slices.Sort(rv.PayTo)
			if len(rv.PayTo) == 0 {
				rv.PayTo = []string{r.Supplier}
			}
		}
		if v.isLender() {
			// The open-claim index names competitors' claims; a lender sees
			// only the amounts available.
			rv.OpenClaims = nil
		}
		out.Receivables = append(out.Receivables, rv)
	}
	for _, c := range wd.Claims {
		out.Counts["claims"]++
		if v.seesClaim(c) {
			out.Claims = append(out.Claims, c)
		}
	}
	for _, g := range wd.Guarantees {
		out.Counts["guarantees"]++
		if g.Guarantor == v.ID || g.Beneficiary == v.ID || g.MSME == v.ID {
			out.Guarantees = append(out.Guarantees, g)
		}
	}
	for _, e := range wd.Evidence {
		out.Counts["evidence"]++
		if e.Dbtr == v.ID || e.Cdtr == v.ID || v.supplierOf(e.ReceivableID) {
			out.Evidence = append(out.Evidence, e)
		}
	}
	for _, c := range wd.Consents {
		if c.Lender == v.ID || v.supplierOf(c.ReceivableID) {
			out.Consents = append(out.Consents, c)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// capacity estimate

// buyerModel is the estimating party's own view of each buyer: tier, group
// and sector are model inputs held off-ledger, not ledger facts.
var buyerModel = map[string]risk.Buyer{
	"buyer":   {Group: "Sahyadri group", Sector: "Automotive", Tier: "A"},
	"buyer2":  {Group: "Godavari group", Sector: "Farm equipment", Tier: "B"},
	"usbuyer": {Group: "Harborline group", Sector: "Apparel retail", Tier: "A"},
}

func (s *Server) estimate(w http.ResponseWriter, r *http.Request) {
	_, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	msme := q.Get("msme")
	if msme == "" {
		msme = v.ID
	}
	in, code := s.estimateInput(v, msme)
	if code != "" {
		fail(w, http.StatusForbidden, code, v.Short+" may not estimate capacity for "+msme)
		return
	}
	in.Stress = risk.Stress{
		DefaultLargestGroup:  q.Get("defaultGroup") == "1",
		SectorShockBps:       int64(atoi(q.Get("sectorShockBps"), 0)),
		GuarantorUnavailable: q.Get("noGuarantor") == "1",
		INRAppreciationBps:   int64(atoi(q.Get("inrBps"), 0)),
	}
	res := risk.Estimate(in)
	writeJSON(w, http.StatusOK, map[string]any{"result": res, "input": in, "codes": risk.Codes})
}

// estimateInput builds the estimate's input from the viewer's own database.
// A supplier may estimate itself; a lender any MSME that consented to it.
func (s *Server) estimateInput(v viewer, msme string) (risk.Input, string) {
	wd := v.w
	allowed := v.ID == msme && v.Role == model.RoleSupplier
	if v.isLender() {
		for _, c := range wd.Consents {
			if c.Lender == v.ID && c.WithdrawnAt == "" && v.supplierOfFor(c.ReceivableID, msme) {
				allowed = true
			}
		}
	}
	if !allowed {
		return risk.Input{}, string(codes.NotAParty)
	}
	in := risk.Input{MSMEID: msme, AsOf: day(0), LedgerBlock: wd.Block, Params: risk.DefaultParams(), RatesMicros: map[string]int64{}}
	for _, fx := range wd.Rates {
		in.RatesMicros[strings.TrimSuffix(fx.Pair, "/INR")] = fx.RateMicros
	}
	buyers := map[string]bool{}
	for _, r := range wd.Receivables {
		if r.Supplier != msme {
			continue
		}
		x := risk.Receivable{ID: r.ID, BuyerID: r.Buyer, Status: string(r.Status), Ccy: r.Amt.Ccy, Amount: r.Amt.Value,
			Available: r.Eligible.Available(), IssueDate: r.IssueDate, DueDate: r.DueDate, PaymentPending: r.PendingEvidence != "",
			RealisationDue: r.RealisationDue}
		if len(r.PaidAt) >= 10 {
			x.PaidAt = r.PaidAt[:10]
		}
		for _, c := range wd.Claims {
			if c.ReceivableID != r.ID || !c.Status.Open() {
				continue
			}
			switch {
			case c.Type == model.ClaimFinancing && c.Status == model.ClaimActive:
				x.Financed += c.Outstanding
			case c.Type == model.ClaimFinancing:
				x.Reserved += c.Outstanding
			case c.Type == model.ClaimPledge:
				x.Pledged += c.Outstanding
			case c.Type == model.ClaimHedge:
				x.Hedged += c.Outstanding
			}
		}
		in.Receivables = append(in.Receivables, x)
		buyers[r.Buyer] = true
	}
	for id := range buyers {
		b := buyerModel[id]
		b.ID = id
		if m, ok := cast.Get(id); ok {
			b.Name = m.Short
		} else {
			b.Name = id
		}
		if b.Group == "" {
			b.Group, b.Sector = id, "Unknown"
		}
		in.Buyers = append(in.Buyers, b)
	}
	slices.SortFunc(in.Buyers, func(a, b risk.Buyer) int { return strings.Compare(a.ID, b.ID) })
	for _, g := range wd.Guarantees {
		if g.MSME != msme || g.Status != model.GuaranteeActive || g.Ccy != model.INR || !model.Before(stamp(0), g.ExpiresAt) {
			continue
		}
		// A lender counts only cover payable to itself.
		if v.isLender() && g.Beneficiary != v.ID {
			continue
		}
		in.Guarantees = append(in.Guarantees, risk.Guarantee{ID: g.ID, Remaining: g.Cover.Available(), ExpiresOn: g.ExpiresAt[:10]})
	}
	return in, ""
}

func (v viewer) supplierOfFor(rcvID, msme string) bool {
	for _, r := range v.w.Receivables {
		if r.ID == rcvID {
			return r.Supplier == msme
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// audit and rejections

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	m, ok := member(w, r.URL.Query().Get("as"))
	if !ok {
		return
	}
	rows, err := s.db.Audit(r.Context(), m.MSP, ws, min(max(atoi(r.URL.Query().Get("limit"), 100), 1), 500))
	if err != nil {
		fail(w, http.StatusBadGateway, "STATE_UNAVAILABLE", err.Error())
		return
	}
	type entry struct {
		Block uint64 `json:"block"`
		model.AuditEvent
		Redacted bool `json:"redacted,omitempty"`
	}
	v := viewer{Member: m}
	out := []entry{}
	for _, row := range rows {
		var ev model.AuditEvent
		if json.Unmarshal(row.Value, &ev) != nil {
			continue
		}
		e := entry{Block: row.Block, AuditEvent: ev}
		if v.isLender() && (v.otherLender(ev.Actor) || mentionsOtherLender(v, ev.Summary)) {
			e.Actor, e.ActorMSP, e.Summary, e.Changes, e.Redacted = "", "", "A transaction that concerns another lender; details are not shared.", nil, true
		}
		out = append(out, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"viewOrg": m.MSP, "entries": out})
}

func mentionsOtherLender(v viewer, text string) bool {
	for _, m := range cast.All {
		if v.otherLender(m.ID) && containsWord(text, m.ID) {
			return true
		}
	}
	return false
}

func containsWord(text, word string) bool {
	for _, f := range strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == ',' || r == '(' || r == ')' || r == ';' }) {
		if f == word {
			return true
		}
	}
	return false
}

func (s *Server) rejections(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	out := s.off.Rejections(ws, min(max(atoi(r.URL.Query().Get("limit"), 100), 1), 500))
	if as := r.URL.Query().Get("as"); as != "" {
		// A participant sees only its own refused attempts.
		mine := out[:0:0]
		for _, x := range out {
			if x.Actor == as {
				mine = append(mine, x)
			}
		}
		out = mine
	}
	for i := range out {
		if info, ok := codes.Lookup(codes.Code(out[i].Code)); ok && out[i].Detail == "" {
			out[i].Detail = info.Reason
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out, "note": "The ledger records only what committed; refused and invalid attempts are logged here, off-ledger."})
}

func (s *Server) codeList(w http.ResponseWriter, _ *http.Request) {
	out := map[string]codes.Info{}
	for _, c := range codes.All() {
		out[string(c)], _ = codes.Lookup(c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ledger": out, "estimate": risk.Codes})
}

// ---------------------------------------------------------------------------
// network

func (s *Server) network(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	type orgView struct {
		MSP    string          `json:"msp"`
		Name   string          `json:"name"`
		Height uint64          `json:"height"`
		DB     string          `json:"stateDatabase"`
		Nodes  map[string]bool `json:"nodes"`
	}
	pings := s.db.Ping(ctx)
	orgs := []orgView{}
	for _, msp := range cast.Orgs {
		o := orgView{MSP: msp, Name: cast.OrgName(msp), DB: "up", Nodes: map[string]bool{}}
		if err := pings[msp]; err != nil {
			o.DB = "down"
		} else {
			o.Height, _ = s.db.Height(ctx, msp)
		}
		for _, addr := range s.cfg.Peers[msp] {
			o.Nodes[addr] = reachable(addr)
		}
		orgs = append(orgs, o)
	}
	ord := map[string]bool{}
	up := 0
	for _, addr := range s.cfg.Orderers {
		ord[addr] = reachable(addr)
		if ord[addr] {
			up++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"orgs": orgs, "orderers": ord,
		"raft":      map[string]any{"up": up, "of": len(s.cfg.Orderers), "writesPossible": up*2 > len(s.cfg.Orderers)},
		"policy":    "Writes need endorsement by 3 of the 4 organisations (MAJORITY); private terms are shared only with the holder bank and Trade.",
		"heightsAt": stamp(0),
	})
}

func reachable(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 400*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// ---------------------------------------------------------------------------
// private terms, as each organisation's own database holds them (D6)

func (s *Server) termsView(w http.ResponseWriter, r *http.Request) {
	ws, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	id := r.PathValue("claim")
	var cl *model.Claim
	for i := range v.w.Claims {
		if v.w.Claims[i].ID == id {
			cl = &v.w.Claims[i]
		}
	}
	if cl == nil {
		fail(w, http.StatusNotFound, string(codes.ClaimNotFound), id)
		return
	}
	coll, ok := model.TermsCollection(cl.HolderMSP)
	if !ok || cl.TermsHash == "" {
		fail(w, http.StatusNotFound, string(codes.PrivateDataUnavailable), "claim "+id+" has no private terms")
		return
	}
	type orgRow struct {
		MSP       string          `json:"msp"`
		Name      string          `json:"name"`
		Member    bool            `json:"member"`
		ValueHash string          `json:"valueHash,omitempty"`
		Value     json.RawMessage `json:"value,omitempty"`
		Matches   *bool           `json:"matchesLedgerHash,omitempty"`
		Error     string          `json:"error,omitempty"`
	}
	rows := []orgRow{}
	for _, msp := range cast.Orgs {
		pv, err := s.db.PrivateView(r.Context(), msp, coll, model.TermsKey(ws, id))
		row := orgRow{MSP: msp, Name: cast.OrgName(msp), Member: pv.Member, ValueHash: pv.ValueHash}
		if err != nil {
			row.Error = err.Error()
		}
		// Only the viewer's own organisation's copy is shown in full.
		if pv.Member && msp == v.MSP {
			row.Value = pv.Value
			h := sha256.Sum256(rawBytes(pv.Value))
			ok := hex.EncodeToString(h[:]) == cl.TermsHash
			row.Matches = &ok
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"claimId": id, "collection": coll, "termsHash": cl.TermsHash, "orgs": rows,
		"note": "Each row is read from that organisation's own database. Non-members hold only a hash of the key and value."})
}

// rawBytes recovers the stored bytes from a jsonb value: terms are stored as
// the canonical JSON the hash was computed over.
func rawBytes(v json.RawMessage) []byte {
	var x any
	if json.Unmarshal(v, &x) != nil {
		return v
	}
	if s, ok := x.(string); ok {
		return []byte(s)
	}
	b, _ := json.Marshal(x)
	return b
}

// ---------------------------------------------------------------------------
// off-ledger documents and subjects (B14, L6)

func (s *Server) document(w http.ResponseWriter, r *http.Request) {
	_, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	d := r.PathValue("digest")
	visible := false
	for _, rc := range v.w.Receivables {
		if rc.DocDigest == d && v.seesReceivable(rc) {
			visible = true
		}
	}
	if !visible {
		fail(w, http.StatusNotFound, string(codes.NotFound), "no visible invoice has this document")
		return
	}
	b, err := s.off.Document(d)
	if err != nil {
		fail(w, http.StatusNotFound, string(codes.NotFound), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"digest": d, "verified": true, "document": json.RawMessage(b),
		"note": "Held off-ledger. The ledger stores only this SHA-256 digest; the API re-checked it before answering."})
}

// subjectVisible reports whether v may resolve fingerprint ref.
func (s *Server) subjectVisible(v viewer, ref string) bool {
	for _, p := range v.w.Participants {
		if p.NameRef == ref {
			return !v.otherLender(p.ID)
		}
	}
	for _, r := range v.w.Receivables {
		if r.Fingerprint == ref {
			return v.seesReceivable(r)
		}
	}
	return false
}

func (s *Server) subject(w http.ResponseWriter, r *http.Request) {
	_, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	ref := r.PathValue("ref")
	if !s.subjectVisible(v, ref) {
		fail(w, http.StatusNotFound, string(codes.NotFound), "no visible record has this fingerprint")
		return
	}
	sub, ok := s.off.Subject(ref)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"ref": ref, "erased": true, "note": "Erased off-ledger. The fingerprint stays on the ledger and no longer resolves."})
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

// erase deletes the viewer's own identifying data, or a supplier's invoice
// identity (DPDP-style erasure). The ledger keeps an unresolvable fingerprint.
func (s *Server) erase(w http.ResponseWriter, r *http.Request) {
	_, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	ref := r.PathValue("ref")
	own := false
	for _, p := range v.w.Participants {
		if p.NameRef == ref && p.ID == v.ID {
			own = true
		}
	}
	for _, rc := range v.w.Receivables {
		if rc.Fingerprint == ref && rc.Supplier == v.ID {
			own = true
		}
	}
	if !own {
		fail(w, http.StatusForbidden, string(codes.NotAParty), "only the data subject (or the invoice's supplier) may erase it")
		return
	}
	done, err := s.off.Erase(ref)
	if err != nil {
		fail(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ref": ref, "erased": done})
}
