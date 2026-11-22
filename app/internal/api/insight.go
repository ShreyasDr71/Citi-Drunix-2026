package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"capitaljaal/app/internal/cast"
	"capitaljaal/app/internal/insight"
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Working capital, track record, early warnings and whom to pay. Each is
// computed by package insight from the viewer's own organisation's state.

// msmeStatements is what each MSME has declared outside the network, as its
// banks would hold it: the latest monthly book-debt statement and the annual
// GST turnover. Fictional demo inputs, kept off-ledger. In a pilot the
// statement is the bank's own record and the turnover comes from GST
// returns with the MSME's consent.
var msmeStatements = map[string]struct{ BookDebts, Turnover int64 }{
	"msme":     {BookDebts: 45 * lakh, Turnover: 240 * lakh},
	"exporter": {BookDebts: 30 * lakh, Turnover: 180 * lakh},
}

// consentedBy reports whether a lender holds an unwithdrawn consent from the
// MSME on any invoice: the relationship that lets it see the MSME's track
// record and warnings, as for the capacity estimate.
func (v viewer) consentedBy(msme string) bool {
	for _, c := range v.w.Consents {
		if c.Lender == v.ID && c.WithdrawnAt == "" && c.ExpiresAt > stamp(0) && v.supplierOfFor(c.ReceivableID, msme) {
			return true
		}
	}
	return false
}

type insightView struct {
	MSME         string            `json:"msme"`
	MSMEName     string            `json:"msmeName"`
	ViewOrg      string            `json:"viewOrg"`
	Block        uint64            `json:"block"`
	Record       insight.Record    `json:"record"`
	Signals      []insight.Signal  `json:"signals"`
	DrawingPower *insight.DPResult `json:"drawingPower,omitempty"`
	Statement    map[string]int64  `json:"statement"`
	SharedWith   []string          `json:"sharedWith"`
	Names        map[string]string `json:"names"`
	Notes        map[string]string `json:"notes"`
	Defaults     insight.DPParams  `json:"defaults"`
	// InvoiceNos maps the drawing power\'s receivable IDs to invoice numbers.
	InvoiceNos map[string]string `json:"invoiceNos"`
}

// insight is one MSME as its lender (or the MSME itself) sees it: drawing
// power for a lender, then the track record and early warnings.
func (s *Server) insight(w http.ResponseWriter, r *http.Request) {
	ws, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	msme := q.Get("msme")
	if msme == "" && v.Role == model.RoleSupplier {
		msme = v.ID
	}
	switch {
	case v.Role == model.RoleSupplier && msme == v.ID:
	case v.isLender() && v.consentedBy(msme):
	default:
		fail(w, http.StatusForbidden, string(codes.NotAParty), v.Short+" has no consent from "+msme+" to see its record")
		return
	}
	out := s.insightFor(ws, v, msme, q)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) insightFor(ws string, v viewer, msme string, q url.Values) insightView {
	wd := v.w
	st := msmeStatements[msme]
	out := insightView{MSME: msme, ViewOrg: cast.OrgName(wd.MSP), Block: wd.Block, Defaults: insight.DefaultDPParams(),
		Statement:  map[string]int64{"bookDebts": st.BookDebts, "turnover": st.Turnover},
		SharedWith: []string{}, Names: map[string]string{},
		Notes: map[string]string{
			"record":   "Counted from every invoice and claim on the network, as " + cast.OrgName(wd.MSP) + "'s own database holds them. Shared only with lenders the MSME has given consent to; withdrawing every consent stops it.",
			"signals":  "Rules, not a decision. Refusals come from the network's refusal log and are counted across every lender without naming any. In a pilot each bank would publish its refusals to the network as pseudonymous events.",
			"turnover": "Declared GST turnover and the book-debt statement are fictional demo inputs held off-ledger. In a pilot they come from GST returns (with consent) and from the bank's own records.",
		}}
	if m, ok := cast.Get(msme); ok {
		out.MSMEName = m.Short
	}
	for _, m := range cast.All {
		if !v.otherLender(m.ID) {
			out.Names[m.ID] = m.Short
		}
	}
	out.Record = insight.TrackRecord(msme, day(0), wd.Receivables, wd.Claims)

	rates := map[string]int64{}
	for _, fx := range wd.Rates {
		rates[strings.TrimSuffix(fx.Pair, "/INR")] = fx.RateMicros
	}
	var refusals []insight.Refusal
	for _, x := range s.off.Rejections(ws, 500) {
		refusals = append(refusals, insight.Refusal{At: x.At, ReceivableID: x.ReceivableID, Lender: x.Actor, Code: x.Code})
	}
	out.Signals = insight.Signals(insight.SignalInput{MSME: msme, AsOf: day(0), Now: time.Now().UTC(), Receivables: wd.Receivables,
		Refusals: refusals, DeclaredTurnover: st.Turnover, RatesMicros: rates})

	for _, c := range wd.Consents {
		if c.WithdrawnAt == "" && c.ExpiresAt > stamp(0) && v.supplierOfFor(c.ReceivableID, msme) && !contains(out.SharedWith, c.Lender) {
			out.SharedWith = append(out.SharedWith, c.Lender)
		}
	}
	if !v.isLender() {
		return out
	}
	out.SharedWith = nil // a lender does not see the MSME's other lenders
	p := insight.DefaultDPParams()
	p.MarginBps = int64(clamp(atoi(q.Get("marginBps"), int(p.MarginBps)), 0, 9000))
	p.MaxAgeDays = clamp(atoi(q.Get("maxAgeDays"), p.MaxAgeDays), 0, 365)
	declared := st.BookDebts
	if d := q.Get("declared"); d != "" {
		if n, err := strconv.ParseInt(d, 10, 64); err == nil && n >= 0 {
			declared = n
		}
	}
	dp := insight.DrawingPower(insight.DPInput{Lender: v.ID, MSME: msme, AsOf: day(0), Now: stamp(0), Declared: declared, Params: p,
		Receivables: wd.Receivables, Claims: wd.Claims, Consents: wd.Consents})
	out.DrawingPower = &dp
	out.InvoiceNos = map[string]string{}
	for _, l := range dp.Lines {
		for _, r := range wd.Receivables {
			if r.ID != l.ReceivableID {
				continue
			}
			if sub, ok := s.off.Subject(r.Fingerprint); ok && sub.Fields["number"] != "" {
				out.InvoiceNos[r.ID] = sub.Fields["number"]
			}
		}
	}
	return out
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func clamp(n, lo, hi int) int { return min(max(n, lo), hi) }

// ---------------------------------------------------------------------------
// taking a charge on every unclaimed eligible invoice

type chargeBody struct {
	As        string `json:"as"`
	MSME      string `json:"msme"`
	MarginBps int64  `json:"marginBps"`
}

type chargeResult struct {
	ReceivableID string `json:"receivableId"`
	Amount       int64  `json:"amount"`
	txResponse
}

// maxCharges bounds one request's writes.
const maxCharges = 12

// charge secures a cash-credit line's drawing power: one PledgeReceivable
// per eligible invoice, for what is still unclaimed on it. Each is an
// ordinary write, checked by the network's rule like any other, so a charge
// on value another lender claimed first is refused.
func (s *Server) charge(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.workspace(w, r)
	if !ok {
		return
	}
	var b chargeBody
	if err := readJSON(r, &b); err != nil {
		fail(w, http.StatusBadRequest, string(codes.BadRequest), err.Error())
		return
	}
	m, ok := member(w, b.As)
	if !ok {
		return
	}
	if m.Role != model.RoleLender {
		fail(w, http.StatusForbidden, string(codes.RoleNotPermitted), "only a lender takes a charge")
		return
	}
	wd, err := s.load(r.Context(), m.MSP, ws)
	if err != nil {
		fail(w, http.StatusBadGateway, "STATE_UNAVAILABLE", err.Error())
		return
	}
	v := viewer{Member: m, w: wd}
	if !v.consentedBy(b.MSME) {
		fail(w, http.StatusForbidden, string(codes.NotAParty), m.Short+" has no consent from "+b.MSME)
		return
	}
	p := insight.DefaultDPParams()
	if b.MarginBps > 0 && b.MarginBps <= 9000 {
		p.MarginBps = b.MarginBps
	}
	dp := insight.DrawingPower(insight.DPInput{Lender: m.ID, MSME: b.MSME, AsOf: day(0), Now: stamp(0), Params: p,
		Receivables: wd.Receivables, Claims: wd.Claims, Consents: wd.Consents})
	var todo []insight.DPLine
	for _, l := range dp.Lines {
		if l.Chargeable > 0 && len(todo) < maxCharges {
			todo = append(todo, l)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	out := make([]chargeResult, len(todo))
	var wg sync.WaitGroup
	for i, l := range todo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := s.write(ctx, ws, m, "PledgeReceivable", txBody{As: m.ID,
				Req:   map[string]any{"receivableId": l.ReceivableID, "amount": l.Chargeable},
				Terms: map[string]any{"facility": "cash credit: hypothecation of book debts", "marginPct": fmt.Sprintf("%.2f", float64(p.MarginBps)/100)}})
			out[i] = chargeResult{ReceivableID: l.ReceivableID, Amount: l.Chargeable, txResponse: res}
		}()
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"charges": out,
		"note": "Each charge is its own transaction, endorsed by 3 of 4 organisations and checked against the invoice's remaining value."})
}

// ---------------------------------------------------------------------------
// whom to pay

type rail struct {
	Source   string `json:"source"` // the EvidenceSource the payment is reported with
	Name     string `json:"name"`
	Evidence string `json:"evidence"`
	Note     string `json:"note,omitempty"`
	// Intent is a payment link for the rail, if it has one (UPI).
	Intent string `json:"intent,omitempty"`
}

type payView struct {
	insight.PayResult
	PayeeName string            `json:"payeeName"`
	InvoiceNo string            `json:"invoiceNo,omitempty"`
	Reference string            `json:"reference"`
	Account   map[string]string `json:"account"`
	Rails     []rail            `json:"rails"`
	Names     map[string]string `json:"names"`
	Note      string            `json:"note"`
}

// upiMax is the general UPI per-transaction limit, in paise. Some payment
// categories allow more; larger amounts go by bank transfer here.
const upiMax = 1 * lakh

// rtgsMin is RTGS's minimum amount, in paise.
const rtgsMin = 2 * lakh

// payInstruction tells the buyer whom to pay for an invoice, on which rails,
// with which reference, by the rule the chaincode will apply when the
// payment is reported. The supplier sees the same, with who holds what.
func (s *Server) payInstruction(w http.ResponseWriter, r *http.Request) {
	ws, v, ok := s.viewerFor(w, r)
	if !ok {
		return
	}
	id := r.PathValue("receivable")
	var rcv *model.Receivable
	for i := range v.w.Receivables {
		if v.w.Receivables[i].ID == id {
			rcv = &v.w.Receivables[i]
		}
	}
	if rcv == nil || (rcv.Buyer != v.ID && rcv.Supplier != v.ID) {
		fail(w, http.StatusNotFound, string(codes.NotAParty), "only the invoice's buyer and supplier see its payment instruction")
		return
	}
	pay := insight.Pay(*rcv, v.w.Claims)
	out := payView{PayResult: pay, Names: map[string]string{}, Reference: "JAAL/" + rcv.ID}
	if m, ok := cast.Get(pay.Payee); ok {
		out.PayeeName = m.Name
	}
	if sub, ok := s.off.Subject(rcv.Fingerprint); ok {
		out.InvoiceNo = sub.Fields["number"]
		out.Reference = "JAAL/" + sub.Fields["number"]
	}
	out.Account = simulatedAccount(ws, pay.Payee, rcv.ID)
	out.Rails = railsFor(*rcv, out)
	if v.ID == rcv.Buyer {
		// The buyer needs the payee, not who else holds what.
		out.Financiers, out.Charges, out.ToSupplier = []insight.Holding{}, []insight.Holding{}, 0
	}
	for _, m := range cast.All {
		out.Names[m.ID] = m.Short
	}
	switch {
	case pay.Assigned && len(pay.Financiers) > 1:
		out.Note = "The invoice is financed by more than one lender. Pay the whole invoice to the largest financier; it passes on the others' shares and the supplier's balance outside the network. The network accepts payment evidence only for a financier of this invoice."
	case pay.Assigned:
		out.Note = "The invoice is financed, so it is owed to the financier, not the supplier. Payment evidence naming the supplier is refused (ASSIGNED_TO_FINANCIER)."
	default:
		out.Note = "Nothing is financed, so the invoice is owed to the supplier. A charge on it is the lender's security and does not change whom you pay."
	}
	writeJSON(w, http.StatusOK, out)
}

// simulatedAccount is a collection account in the payee's name, in the shape
// of real ones, marked as simulated: a virtual account per invoice, so the
// payee can match the money to the invoice.
func simulatedAccount(ws, payee, rcvID string) map[string]string {
	h := sha256.Sum256([]byte(ws + "|" + payee + "|" + rcvID))
	digits := strings.Map(func(r rune) rune {
		if r >= 'a' {
			return '0' + (r-'a')%10
		}
		return r
	}, hex.EncodeToString(h[:]))[:12]
	code := strings.ToUpper(payee)
	if len(code) > 6 {
		code = code[:6]
	}
	return map[string]string{
		"accountNumber": "JAAL" + digits,
		"ifsc":          "TEST0" + code + strings.Repeat("X", 6-len(code)),
		"upi":           "jaal." + strings.ToLower(rcvID) + "@testupi",
		"simulated":     "true",
	}
}

// railsFor lists the rails a payment can arrive on, each with the evidence
// it produces: a UTR for a domestic transfer (NEFT, RTGS, IMPS, UPI), a
// mandate debit reference for NACH, a UETR for a cross-border payment.
func railsFor(r model.Receivable, p payView) []rail {
	if r.IsForeign() {
		return []rail{
			{Source: string(model.SourceCrossBorderUETR), Name: "Cross-border transfer (SWIFT gpi)", Evidence: "UETR",
				Note: "Quote the reference in the remittance information; your bank's UETR is the evidence."},
			{Source: string(model.SourceExportRealisation), Name: "Export realisation certificate", Evidence: "Certificate reference",
				Note: "The exporter's bank certifies the proceeds were realised; this also closes the invoice's hedges."},
		}
	}
	bank := rail{Source: string(model.SourceDomesticTransfer), Name: "Bank transfer: NEFT or IMPS", Evidence: "UTR"}
	if r.Amt.Value >= rtgsMin {
		bank.Name = "Bank transfer: RTGS or NEFT"
		bank.Note = "RTGS is real-time, for amounts of ₹2 lakh and more."
	}
	out := []rail{bank,
		{Source: string(model.SourceMandateDebit), Name: "NACH debit mandate", Evidence: "Mandate debit reference",
			Note: "The payee debits your account on the due date under your mandate, as TReDS platforms do through NPCI's NACH."}}
	if r.Amt.Value <= upiMax {
		v := url.Values{}
		v.Set("pa", p.Account["upi"])
		v.Set("pn", p.PayeeName)
		v.Set("am", fmt.Sprintf("%d.%02d", r.Amt.Value/100, r.Amt.Value%100))
		v.Set("cu", "INR")
		v.Set("tn", p.Reference)
		out = append(out, rail{Source: string(model.SourceDomesticTransfer), Name: "UPI", Evidence: "UTR (UPI reference)",
			Intent: "upi://pay?" + v.Encode(), Note: "Simulated payee address; the link has the shape of a UPI payment link."})
	}
	return out
}
