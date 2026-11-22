// Package insight turns the ledger into the views a working-capital banker,
// a buyer and an MSME act on. Each is computed from one organisation's own
// committed state, with rules only: no AI, no randomness, and every figure
// traceable to ledger records or to an input the caller supplied.
//
//   - DrawingPower: a cash-credit line's drawing power from the MSME's
//     invoices on the network, not from its monthly book-debt statement.
//   - Pay: whom a buyer must pay for an invoice, and why.
//   - Record: the MSME's verified track record.
//   - Signals: early warnings no single bank can see on its own.
//
// Amounts are integer minor units (paise or cents), as on the ledger.
package insight

import (
	"slices"
	"strings"
	"time"

	"capitaljaal/chaincode/model"
)

// ---------------------------------------------------------------------------
// Drawing power

// DPParams are the bank's own policy for the facility. They are inputs, not
// ledger facts; the defaults are illustrative.
type DPParams struct {
	// MarginBps is the margin kept on eligible book debts (2500 = 25%).
	MarginBps int64 `json:"marginBps"`
	// MaxAgeDays excludes invoices issued longer ago than this.
	MaxAgeDays int `json:"maxAgeDays"`
}

// DefaultDPParams is an illustrative policy: a 25% margin, and invoices up
// to 90 days old.
func DefaultDPParams() DPParams { return DPParams{MarginBps: 2500, MaxAgeDays: 90} }

// DPInput is one lender's view of one MSME.
type DPInput struct {
	Lender string
	MSME   string
	// AsOf is today (YYYY-MM-DD); Now is the current time (RFC 3339), for
	// consent expiry.
	AsOf, Now string
	// Declared is the book-debt total from the MSME's latest statement to
	// the bank, in paise; zero if not given.
	Declared    int64
	Params      DPParams
	Receivables []model.Receivable
	Claims      []model.Claim
	Consents    []model.Consent
}

// DPLine is one invoice's part in the drawing power.
type DPLine struct {
	ReceivableID string `json:"receivableId"`
	BuyerID      string `json:"buyerId"`
	Amount       int64  `json:"amount"`
	IssueDate    string `json:"issueDate"`
	DueDate      string `json:"dueDate"`
	// ClaimedByOthers is financing and charges held by other lenders.
	ClaimedByOthers int64 `json:"claimedByOthers"`
	// OwnFinancing is this lender's own invoice financing, funded separately.
	OwnFinancing int64 `json:"ownFinancing"`
	// Charged is this lender's own charge (hypothecation) on the invoice.
	Charged int64 `json:"charged"`
	// Unclaimed is what nobody has claimed yet.
	Unclaimed int64 `json:"unclaimed"`
	// Eligible is what counts towards drawing power: Charged plus Unclaimed,
	// when the invoice qualifies and the lender may take a charge.
	Eligible int64 `json:"eligible"`
	// Chargeable is unclaimed value this lender may still take a charge on.
	Chargeable int64 `json:"chargeable"`
	// Excluded is why the invoice does not count, if it does not.
	Excluded string `json:"excluded,omitempty"`
}

// DPResult is the drawing power, as a waterfall from the declared statement.
type DPResult struct {
	MSME     string   `json:"msme"`
	AsOf     string   `json:"asOf"`
	Params   DPParams `json:"params"`
	Declared int64    `json:"declared"`
	// NotOnNetwork is declared book debts the network does not show, or
	// that the MSME has not opened to this lender. Zero when the network
	// backs the whole statement.
	NotOnNetwork int64 `json:"notOnNetwork"`
	// Verified is the open INR invoices the network shows this lender.
	Verified        int64 `json:"verified"`
	ClaimedByOthers int64 `json:"claimedByOthers"`
	OwnFinancing    int64 `json:"ownFinancing"`
	Ineligible      int64 `json:"ineligible"`
	Eligible        int64 `json:"eligible"`
	Margin          int64 `json:"margin"`
	DrawingPower    int64 `json:"drawingPower"`
	// Secured is the drawing power backed by this lender's own charges on
	// the network; Unsecured rests on invoices another lender could still
	// finance or charge.
	Secured    int64    `json:"secured"`
	Unsecured  int64    `json:"unsecured"`
	Chargeable int64    `json:"chargeable"`
	Lines      []DPLine `json:"lines"`
	// ForeignSkipped counts foreign-currency invoices, which a domestic
	// cash-credit line does not draw on.
	ForeignSkipped int `json:"foreignSkipped"`
}

// Exclusion reasons.
const (
	ExNotAccepted   = "Not accepted by the buyer"
	ExDisputed      = "Disputed by the buyer"
	ExOverdue       = "Past its due date"
	ExTooOld        = "Older than the facility's age limit"
	ExPaymentReport = "Payment reported, awaiting confirmation"
	ExNoConsent     = "No consent from the MSME to take a charge"
	ExFullyClaimed  = "Fully claimed by other lenders"
)

// DrawingPower computes the drawing power of a cash-credit line from the
// ledger. The rule that protects it is the network's one rule: a charge
// taken here draws on the same value as every other lender's claims.
func DrawingPower(in DPInput) DPResult {
	out := DPResult{MSME: in.MSME, AsOf: in.AsOf, Params: in.Params, Declared: in.Declared, Lines: []DPLine{}}
	for _, r := range in.Receivables {
		if r.Supplier != in.MSME || !visibleTo(in.Lender, r.ID, in.Consents, in.Claims) {
			continue
		}
		if r.Status == model.RcvPaid || r.Status == model.RcvCancelled {
			continue
		}
		if r.IsForeign() {
			out.ForeignSkipped++
			continue
		}
		ln := DPLine{ReceivableID: r.ID, BuyerID: r.Buyer, Amount: r.Amt.Value, IssueDate: r.IssueDate, DueDate: r.DueDate,
			Unclaimed: r.Eligible.Available()}
		for _, c := range in.Claims {
			if c.ReceivableID != r.ID || !c.Status.Open() || c.Bucket != model.BucketEligible {
				continue
			}
			switch {
			case c.Holder != in.Lender:
				ln.ClaimedByOthers += c.Outstanding
			case c.Type == model.ClaimPledge:
				ln.Charged += c.Outstanding
			default:
				ln.OwnFinancing += c.Outstanding
			}
		}
		consent := mayCharge(in.Lender, r.ID, in.Consents, in.Now)
		switch {
		case r.Status == model.RcvRegistered:
			ln.Excluded = ExNotAccepted
		case r.Status == model.RcvDisputed:
			ln.Excluded = ExDisputed
		case r.DueDate < in.AsOf:
			ln.Excluded = ExOverdue
		case in.Params.MaxAgeDays > 0 && daysBetween(r.IssueDate, in.AsOf) > in.Params.MaxAgeDays:
			ln.Excluded = ExTooOld
		case r.PendingEvidence != "":
			ln.Excluded = ExPaymentReport
		case !consent && ln.Charged == 0:
			ln.Excluded = ExNoConsent
		case ln.Unclaimed == 0 && ln.Charged == 0:
			ln.Excluded = ExFullyClaimed
		}
		if ln.Excluded == "" {
			ln.Eligible = ln.Charged
			if consent {
				ln.Eligible += ln.Unclaimed
				ln.Chargeable = ln.Unclaimed
			}
		}
		// The eligible value, not the face amount, is what claims draw on.
		out.Verified += r.Eligible.Capacity
		out.ClaimedByOthers += ln.ClaimedByOthers
		out.OwnFinancing += ln.OwnFinancing
		out.Ineligible += ln.Charged + ln.Unclaimed - ln.Eligible
		out.Eligible += ln.Eligible
		out.Chargeable += ln.Chargeable
		out.Secured += ln.Charged
		out.Lines = append(out.Lines, ln)
	}
	if in.Declared > out.Verified {
		out.NotOnNetwork = in.Declared - out.Verified
	}
	out.Margin = out.Eligible * in.Params.MarginBps / 10_000
	out.DrawingPower = out.Eligible - out.Margin
	// The same margin applies to the secured part.
	out.Secured -= out.Secured * in.Params.MarginBps / 10_000
	out.Unsecured = out.DrawingPower - out.Secured
	slices.SortFunc(out.Lines, func(a, b DPLine) int { return strings.Compare(a.IssueDate+a.ReceivableID, b.IssueDate+b.ReceivableID) })
	return out
}

// visibleTo reports whether a lender may see an invoice: the MSME gave it a
// consent, or it holds a claim on it.
func visibleTo(lender, rcvID string, consents []model.Consent, claims []model.Claim) bool {
	for _, c := range consents {
		if c.ReceivableID == rcvID && c.Lender == lender {
			return true
		}
	}
	for _, c := range claims {
		if c.ReceivableID == rcvID && c.Holder == lender {
			return true
		}
	}
	return false
}

// mayCharge reports whether the MSME's consent lets the lender take a
// charge on the invoice now.
func mayCharge(lender, rcvID string, consents []model.Consent, now string) bool {
	for _, c := range consents {
		if c.ReceivableID == rcvID && c.Lender == lender && c.Allows(model.ClaimPledge, now) {
			return true
		}
	}
	return false
}

// daysBetween is the whole days from a to b (YYYY-MM-DD); 0 if either is bad.
func daysBetween(a, b string) int {
	ta, err1 := time.Parse(time.DateOnly, a)
	tb, err2 := time.Parse(time.DateOnly, b)
	if err1 != nil || err2 != nil {
		return 0
	}
	return int(tb.Sub(ta).Hours() / 24)
}

// ---------------------------------------------------------------------------
// Who to pay

// Holding is one lender's open claims of one type on an invoice.
type Holding struct {
	Holder      string `json:"holder"`
	Type        string `json:"type"`
	Outstanding int64  `json:"outstanding"`
}

// PayResult is whom the buyer pays for one invoice.
type PayResult struct {
	ReceivableID string    `json:"receivableId"`
	Amount       model.Amt `json:"amount"`
	// Payee is the one participant the payment evidence may name: the
	// supplier while nothing is financed, otherwise a financier.
	Payee string `json:"payee"`
	// Assigned is true when the invoice is financed, so the supplier is no
	// longer the payee.
	Assigned bool `json:"assigned"`
	// Financiers are every lender with active financing, largest first; the
	// payee is the first. With several, the payee settles the others' shares
	// off-network.
	Financiers []Holding `json:"financiers"`
	// Charges are lenders' charges on the invoice. A charge is security, not
	// an assignment: it does not change the payee, and it closes when the
	// payment is confirmed.
	Charges []Holding `json:"charges"`
	// ToSupplier is what the payee owes the supplier after its own
	// financing: the invoice less all active financing.
	ToSupplier int64 `json:"toSupplier"`
	// Payable is false when the invoice cannot be paid through the network
	// now, with Why saying so.
	Payable bool   `json:"payable"`
	Why     string `json:"why,omitempty"`
}

// Pay works out whom an invoice is owed to, by the same rule the chaincode
// applies when payment is reported (ReportPayment's entitlement check).
func Pay(r model.Receivable, claims []model.Claim) PayResult {
	out := PayResult{ReceivableID: r.ID, Amount: r.Amt, Payee: r.Supplier, Financiers: []Holding{}, Charges: []Holding{}}
	fin := map[string]int64{}
	chg := map[string]int64{}
	for _, c := range claims {
		if c.ReceivableID != r.ID || c.Status != model.ClaimActive {
			continue
		}
		switch c.Type {
		case model.ClaimFinancing:
			fin[c.Holder] += c.Outstanding
		case model.ClaimPledge:
			chg[c.Holder] += c.Outstanding
		}
	}
	out.Financiers = holdings(fin, string(model.ClaimFinancing))
	out.Charges = holdings(chg, string(model.ClaimPledge))
	financed := int64(0)
	for _, f := range out.Financiers {
		financed += f.Outstanding
	}
	out.ToSupplier = max(r.Amt.Value-financed, 0)
	if len(out.Financiers) > 0 {
		out.Payee, out.Assigned = out.Financiers[0].Holder, true
	}
	switch {
	case r.Status == model.RcvPaid:
		out.Why = "Already paid."
	case r.PendingEvidence != "":
		out.Why = "A payment is already reported and awaiting the payee."
	case r.Status != model.RcvAccepted:
		out.Why = "Only an accepted, undisputed invoice is paid through the network."
	default:
		out.Payable = true
	}
	return out
}

// holdings orders amounts by holder, largest first, then by ID.
func holdings(m map[string]int64, typ string) []Holding {
	out := []Holding{}
	for h, v := range m {
		out = append(out, Holding{Holder: h, Type: typ, Outstanding: v})
	}
	slices.SortFunc(out, func(a, b Holding) int {
		if a.Outstanding != b.Outstanding {
			if a.Outstanding > b.Outstanding {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Holder, b.Holder)
	})
	return out
}

// ---------------------------------------------------------------------------
// Track record

// Record is an MSME's verified track record on the network, in INR. Every
// figure is counted from ledger records.
type Record struct {
	MSME string `json:"msme"`
	AsOf string `json:"asOf"`
	// Since is the issue date of its earliest invoice on the network.
	Since    string `json:"since,omitempty"`
	Invoices int    `json:"invoices"`
	Value    int64  `json:"value"`
	// Foreign counts foreign-currency invoices, not included in Value.
	Foreign  int `json:"foreign"`
	Accepted int `json:"accepted"`
	Disputed int `json:"disputed"`
	Paid     int `json:"paid"`
	// OnTime is paid on or before the due date; LateDays is the average
	// days late of those paid after it.
	OnTime   int `json:"onTime"`
	Late     int `json:"late"`
	LateDays int `json:"lateDays"`
	// Overdue is accepted, unpaid and past due.
	Overdue int `json:"overdue"`
	// Financed and Repaid count financing claims, and the value of those
	// closed by confirmed payment on the network.
	Financed    int   `json:"financed"`
	Repaid      int   `json:"repaid"`
	RepaidValue int64 `json:"repaidValue"`
	WrittenOff  int   `json:"writtenOff"`
	// OpenClaims is financing and charges outstanding now.
	OpenClaims int64 `json:"openClaims"`
	// OverClaimed is invoices whose claims exceed their value: always zero,
	// because the network refuses such a claim.
	OverClaimed int `json:"overClaimed"`
}

// TrackRecord counts an MSME's history from every receivable and claim in
// one organisation's state. Every organisation's state holds them all; the
// caller decides who may see the result.
func TrackRecord(msme, asOf string, receivables []model.Receivable, claims []model.Claim) Record {
	out := Record{MSME: msme, AsOf: asOf}
	ids := map[string]bool{}
	lateDays := 0
	for _, r := range receivables {
		if r.Supplier != msme || r.Status == model.RcvCancelled {
			continue
		}
		ids[r.ID] = true
		out.Invoices++
		if out.Since == "" || r.IssueDate < out.Since {
			out.Since = r.IssueDate
		}
		if r.IsForeign() {
			out.Foreign++
		} else {
			out.Value += r.Amt.Value
		}
		if r.Eligible.Claimed > r.Eligible.Capacity || (r.FXExposure != nil && r.FXExposure.Claimed > r.FXExposure.Capacity) {
			out.OverClaimed++
		}
		switch r.Status {
		case model.RcvAccepted:
			out.Accepted++
			if r.DueDate < asOf {
				out.Overdue++
			}
		case model.RcvDisputed:
			out.Accepted++
			out.Disputed++
		case model.RcvPaid:
			out.Accepted++
			out.Paid++
			paid := r.PaidAt
			if len(paid) > 10 {
				paid = paid[:10]
			}
			if paid <= r.DueDate {
				out.OnTime++
			} else {
				out.Late++
				lateDays += daysBetween(r.DueDate, paid)
			}
		}
	}
	if out.Late > 0 {
		out.LateDays = lateDays / out.Late
	}
	for _, c := range claims {
		if !ids[c.ReceivableID] || c.Bucket != model.BucketEligible {
			continue
		}
		if c.Type == model.ClaimFinancing && c.Status != model.ClaimReserved && c.Status != model.ClaimCancelled && c.Status != model.ClaimExpired {
			out.Financed++
			if c.Status == model.ClaimSettled {
				out.Repaid++
				if c.Amt.Ccy == model.INR {
					out.RepaidValue += c.Amt.Value
				}
			}
		}
		if c.ReductionReason == model.ReasonWriteOff {
			out.WrittenOff++
		}
		if c.Status == model.ClaimActive && c.Amt.Ccy == model.INR {
			out.OpenClaims += c.Outstanding
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Early warnings

// Refusal is one refused claim on one invoice, from the refusal log. The
// lender is kept only to count distinct lenders; it is never shown.
type Refusal struct {
	At           string
	ReceivableID string
	Lender       string
	Code         string
}

// OverClaimCodes are the refusals that mean a claim was asked beyond what
// the invoice had left.
var OverClaimCodes = []string{"INSUFFICIENT_AVAILABLE", "PLEDGE_EXCEEDS_AVAILABLE", "HEDGE_EXCEEDS_EXPOSURE"}

// SignalInput is what the warnings are computed from.
type SignalInput struct {
	MSME string
	// AsOf is today (YYYY-MM-DD); Now is the current time.
	AsOf        string
	Now         time.Time
	Receivables []model.Receivable
	Refusals    []Refusal
	// DeclaredTurnover is the MSME's declared annual GST turnover, in paise;
	// zero if unknown.
	DeclaredTurnover int64
	// RatesMicros converts foreign currency to INR (INR per unit x 1e6).
	RatesMicros map[string]int64
}

// Signal is one early warning.
type Signal struct {
	Code     string `json:"code"`
	Severity string `json:"severity"` // HIGH or WATCH
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	// Subject is the participant the signal is about, beyond the MSME
	// (a buyer), if any.
	Subject string `json:"subject,omitempty"`
	// Figures are the numbers behind the signal, for the screen to format.
	Figures map[string]int64 `json:"figures"`
}

// Signal codes.
const (
	SigOverClaims = "OVER_CLAIM_REFUSALS"
	SigTurnover   = "INVOICES_EXCEED_TURNOVER"
	SigBuyerSpike = "BUYER_VOLUME_SPIKE"
	SigDisputes   = "DISPUTED_INVOICES"
	SigOverdue    = "OVERDUE_INVOICES"
)

// Signals are rules over the ledger and the refusal log. None names a
// lender, and none is a decision: each says what to look at, and why.
func Signals(in SignalInput) []Signal {
	out := []Signal{}
	mine := map[string]model.Receivable{}
	for _, r := range in.Receivables {
		if r.Supplier == in.MSME && r.Status != model.RcvCancelled {
			mine[r.ID] = r
		}
	}

	// 1. Claims refused for asking beyond what an invoice had left, across
	// every lender, in the last seven days.
	n, lenders := 0, map[string]bool{}
	since := in.Now.Add(-7 * 24 * time.Hour)
	for _, x := range in.Refusals {
		if _, ok := mine[x.ReceivableID]; !ok || !slices.Contains(OverClaimCodes, x.Code) {
			continue
		}
		if t, err := time.Parse(time.RFC3339, x.At); err != nil || t.Before(since) {
			continue
		}
		n++
		lenders[x.Lender] = true
	}
	if n > 0 {
		sev := "WATCH"
		if n >= 2 || len(lenders) >= 2 {
			sev = "HIGH"
		}
		out = append(out, Signal{Code: SigOverClaims, Severity: sev,
			Title:   "Claims refused for exceeding what an invoice had left",
			Detail:  "In the last 7 days, lenders on the network asked for more against this MSME's invoices than was left. Each request was refused before any money moved. No single lender can see this pattern; the network can. Lenders are not named.",
			Figures: map[string]int64{"refusals": int64(n), "lenders": int64(len(lenders))}})
	}

	// 2. Invoices issued in the last 12 months above declared GST turnover.
	if in.DeclaredTurnover > 0 {
		var issued int64
		for _, r := range mine {
			if d := daysBetween(r.IssueDate, in.AsOf); d < 0 || d > 365 {
				continue
			}
			issued += inINR(r.Amt, in.RatesMicros)
		}
		if issued > in.DeclaredTurnover {
			out = append(out, Signal{Code: SigTurnover, Severity: "HIGH",
				Title:   "Invoices on the network exceed declared turnover",
				Detail:  "Invoices issued in the last 12 months add up to more than the turnover the MSME declared. Genuine invoices cannot exceed actual sales; check for invoices raised without a sale.",
				Figures: map[string]int64{"issued": issued, "declared": in.DeclaredTurnover}})
		}
	}

	// 3. A sudden jump in invoices to one buyer: the last 30 days against
	// the monthly average of the 90 days before, by issue date.
	type vol struct{ recent, before int64 }
	byBuyer := map[string]*vol{}
	for _, r := range mine {
		d := daysBetween(r.IssueDate, in.AsOf)
		if d < 0 || d > 120 {
			continue
		}
		v := byBuyer[r.Buyer]
		if v == nil {
			v = &vol{}
			byBuyer[r.Buyer] = v
		}
		if d <= 30 {
			v.recent += inINR(r.Amt, in.RatesMicros)
		} else {
			v.before += inINR(r.Amt, in.RatesMicros)
		}
	}
	buyers := make([]string, 0, len(byBuyer))
	for b := range byBuyer {
		buyers = append(buyers, b)
	}
	slices.Sort(buyers)
	for _, b := range buyers {
		v := byBuyer[b]
		monthly := v.before / 3
		if monthly > 0 && v.recent >= 5*100_000*100 && v.recent >= 3*monthly {
			out = append(out, Signal{Code: SigBuyerSpike, Severity: "WATCH",
				Title:   "Sudden jump in invoices to one buyer",
				Detail:  "Invoices to this buyer in the last 30 days are at least three times the monthly average of the 90 days before. It can be real growth; it is also how invented invoices to a familiar buyer show up.",
				Subject: b, Figures: map[string]int64{"recent": v.recent, "monthlyBefore": monthly}})
		}
	}

	// 4. Disputed and overdue invoices.
	var open, disputed, overdue int
	var overdueValue int64
	for _, r := range mine {
		switch r.Status {
		case model.RcvAccepted:
			open++
			if r.DueDate < in.AsOf {
				overdue++
				overdueValue += inINR(r.Amt, in.RatesMicros)
			}
		case model.RcvDisputed:
			open++
			disputed++
		}
	}
	if disputed > 0 && disputed*5 >= open {
		out = append(out, Signal{Code: SigDisputes, Severity: "WATCH",
			Title:   "A fifth or more of open invoices are disputed",
			Detail:  "Buyers dispute a large share of this MSME's open invoices. Disputed invoices cannot be financed or charged.",
			Figures: map[string]int64{"disputed": int64(disputed), "open": int64(open)}})
	}
	if overdue > 0 {
		out = append(out, Signal{Code: SigOverdue, Severity: "WATCH",
			Title:   "Accepted invoices past their due date",
			Detail:  "Buyers have not paid these accepted invoices by their due date.",
			Figures: map[string]int64{"overdue": int64(overdue), "value": overdueValue}})
	}
	return out
}

// inINR values an amount in paise at the reference rate; foreign amounts
// without a rate count as zero.
func inINR(a model.Amt, rates map[string]int64) int64 {
	if a.Ccy == model.INR {
		return a.Value
	}
	return a.Value * rates[a.Ccy] / 1_000_000
}
