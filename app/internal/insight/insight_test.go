package insight

import (
	"testing"
	"time"

	"capitaljaal/chaincode/model"
	"capitaljaal/chaincode/rules"
)

const lakh = 100_000 * 100

func inv(id, buyer string, value int64, issue, due string, st model.ReceivableStatus, claimed int64) model.Receivable {
	return model.Receivable{Base: model.Base{ID: id}, Supplier: "msme", Buyer: buyer, Amt: model.Amt{Ccy: model.INR, Value: value},
		IssueDate: issue, DueDate: due, Status: st, Eligible: rules.Bucket{Capacity: value, Claimed: claimed}}
}

func claim(id, rcv, holder string, typ model.ClaimType, out int64, st model.ClaimStatus) model.Claim {
	return model.Claim{Base: model.Base{ID: id}, ReceivableID: rcv, Holder: holder, Type: typ, Bucket: model.BucketEligible,
		Amt: model.Amt{Ccy: model.INR, Value: out}, Outstanding: out, Status: st}
}

func consent(rcv, lender string, p ...model.ClaimType) model.Consent {
	return model.Consent{ReceivableID: rcv, Lender: lender, Purposes: p, ExpiresAt: "2027-01-01T00:00:00Z"}
}

// The seeded portfolio, seen by BankA: the waterfall adds up, other
// lenders' claims and BankA's own financing are taken out, and only what
// BankA may charge counts.
func TestDrawingPowerWaterfall(t *testing.T) {
	in := DPInput{Lender: "bankA", MSME: "msme", AsOf: "2026-11-22", Now: "2026-11-22T10:00:00Z", Declared: 50 * lakh, Params: DefaultDPParams(),
		Receivables: []model.Receivable{
			inv("K1", "buyer", 12*lakh, "2026-11-12", "2027-01-11", model.RcvAccepted, 5*lakh), // BankA financed 5
			inv("K2", "buyer", 8*lakh, "2026-11-16", "2027-01-01", model.RcvAccepted, 3*lakh),  // BankB charge 3
			inv("K3", "buyer2", 6*lakh, "2026-11-17", "2027-01-16", model.RcvAccepted, 2*lakh), // BankA charge 2
			inv("K4", "buyer2", 2*lakh, "2026-07-01", "2026-11-01", model.RcvAccepted, 0),      // overdue
			inv("K5", "buyer2", 3*lakh, "2026-11-20", "2027-01-21", model.RcvRegistered, 0),    // not accepted
			inv("K6", "buyer", 4*lakh, "2026-11-20", "2027-01-21", model.RcvAccepted, 0),       // financing consent only
			inv("X", "buyer", 9*lakh, "2026-11-20", "2027-01-21", model.RcvAccepted, 0),        // not opened to BankA
		},
		Claims: []model.Claim{
			claim("C1", "K1", "bankA", model.ClaimFinancing, 5*lakh, model.ClaimActive),
			claim("C2", "K2", "bankB", model.ClaimPledge, 3*lakh, model.ClaimActive),
			claim("C3", "K3", "bankA", model.ClaimPledge, 2*lakh, model.ClaimActive),
		},
		Consents: []model.Consent{
			consent("K1", "bankA", model.ClaimFinancing, model.ClaimPledge), consent("K2", "bankA", model.ClaimPledge),
			consent("K3", "bankA", model.ClaimPledge), consent("K4", "bankA", model.ClaimPledge), consent("K5", "bankA", model.ClaimPledge),
			consent("K6", "bankA", model.ClaimFinancing),
		},
	}
	r := DrawingPower(in)
	if r.Verified != 35*lakh {
		t.Fatalf("verified %d, want 35 lakh (X is not opened to BankA)", r.Verified)
	}
	if r.Verified != r.ClaimedByOthers+r.OwnFinancing+r.Ineligible+r.Eligible {
		t.Fatalf("waterfall does not add up: %+v", r)
	}
	// Eligible: K1 7 + K2 5 + K3 (2 charged + 4 unclaimed) = 18 lakh.
	if r.ClaimedByOthers != 3*lakh || r.OwnFinancing != 5*lakh || r.Eligible != 18*lakh || r.Ineligible != 9*lakh {
		t.Fatalf("got others %d own %d eligible %d ineligible %d", r.ClaimedByOthers, r.OwnFinancing, r.Eligible, r.Ineligible)
	}
	if r.Margin != 450*100_000/10*10 || r.DrawingPower != 1350*1000*100 {
		t.Fatalf("margin %d, drawing power %d", r.Margin, r.DrawingPower)
	}
	if r.Secured != 150_000*100 || r.Unsecured != r.DrawingPower-r.Secured || r.Chargeable != 16*lakh {
		t.Fatalf("secured %d unsecured %d chargeable %d", r.Secured, r.Unsecured, r.Chargeable)
	}
	if r.NotOnNetwork != 15*lakh {
		t.Fatalf("not on network %d", r.NotOnNetwork)
	}
	want := map[string]string{"K4": ExOverdue, "K5": ExNotAccepted, "K6": ExNoConsent}
	for _, l := range r.Lines {
		if l.Excluded != want[l.ReceivableID] {
			t.Errorf("%s excluded %q, want %q", l.ReceivableID, l.Excluded, want[l.ReceivableID])
		}
	}
}

// A withdrawn consent stops new charges, but a charge already taken still
// counts: it is the bank's security on the ledger.
func TestDrawingPowerKeepsExistingCharge(t *testing.T) {
	c := consent("K3", "bankA", model.ClaimPledge)
	c.WithdrawnAt = "2026-11-21T00:00:00Z"
	r := DrawingPower(DPInput{Lender: "bankA", MSME: "msme", AsOf: "2026-11-22", Now: "2026-11-22T10:00:00Z", Params: DPParams{MarginBps: 0},
		Receivables: []model.Receivable{inv("K3", "buyer2", 6*lakh, "2026-11-17", "2027-01-16", model.RcvAccepted, 2*lakh)},
		Claims:      []model.Claim{claim("C3", "K3", "bankA", model.ClaimPledge, 2*lakh, model.ClaimActive)},
		Consents:    []model.Consent{c}})
	if r.Eligible != 2*lakh || r.Chargeable != 0 || r.Ineligible != 4*lakh {
		t.Fatalf("eligible %d chargeable %d ineligible %d", r.Eligible, r.Chargeable, r.Ineligible)
	}
}

func TestDrawingPowerAgeLimit(t *testing.T) {
	r := DrawingPower(DPInput{Lender: "bankA", MSME: "msme", AsOf: "2026-11-22", Now: "2026-11-22T10:00:00Z", Params: DefaultDPParams(),
		Receivables: []model.Receivable{inv("K", "buyer", 5*lakh, "2026-08-01", "2026-12-30", model.RcvAccepted, 0)},
		Consents:    []model.Consent{consent("K", "bankA", model.ClaimPledge)}})
	if r.Lines[0].Excluded != ExTooOld || r.Eligible != 0 {
		t.Fatalf("%+v", r.Lines[0])
	}
}

// The payee follows the chaincode's rule: the supplier until the invoice is
// financed, then the largest financier. A charge never changes the payee.
func TestPay(t *testing.T) {
	r := inv("R", "buyer", 10*lakh, "2026-11-01", "2026-12-30", model.RcvAccepted, 0)
	if p := Pay(r, []model.Claim{claim("P", "R", "bankB", model.ClaimPledge, 3*lakh, model.ClaimActive)}); p.Payee != "msme" || p.Assigned || len(p.Charges) != 1 || !p.Payable {
		t.Fatalf("charged only: %+v", p)
	}
	p := Pay(r, []model.Claim{
		claim("A", "R", "bankA", model.ClaimFinancing, 4*lakh, model.ClaimActive),
		claim("B", "R", "bankB", model.ClaimFinancing, 5*lakh, model.ClaimActive),
		claim("Z", "R", "bankA", model.ClaimFinancing, 1*lakh, model.ClaimReserved), // not funded: no assignment
	})
	if p.Payee != "bankB" || !p.Assigned || len(p.Financiers) != 2 || p.ToSupplier != 1*lakh {
		t.Fatalf("financed: %+v", p)
	}
	r.PendingEvidence = "EVD-1"
	if p := Pay(r, nil); p.Payable {
		t.Fatal("payable while evidence is pending")
	}
}

func TestTrackRecord(t *testing.T) {
	paidOnTime := inv("P1", "buyer", 2*lakh, "2026-08-01", "2026-10-01", model.RcvPaid, 0)
	paidOnTime.PaidAt = "2026-09-30T10:00:00Z"
	paidLate := inv("P2", "buyer2", 3*lakh, "2026-08-01", "2026-10-01", model.RcvPaid, 0)
	paidLate.PaidAt = "2026-10-11T10:00:00Z"
	settled := claim("S", "P2", "bankA", model.ClaimFinancing, 0, model.ClaimSettled)
	settled.Amt.Value = 2 * lakh
	other := inv("other", "buyer", 9*lakh, "2026-11-01", "2026-12-01", model.RcvAccepted, 0)
	other.Supplier = "exporter"
	rec := TrackRecord("msme", "2026-11-22", []model.Receivable{
		paidOnTime, paidLate,
		inv("O", "buyer", 5*lakh, "2026-09-01", "2026-11-01", model.RcvAccepted, 0),
		inv("D", "buyer", 1*lakh, "2026-11-01", "2026-12-01", model.RcvDisputed, 0),
		other,
	}, []model.Claim{settled})
	if rec.Invoices != 4 || rec.Value != 11*lakh || rec.Paid != 2 || rec.OnTime != 1 || rec.Late != 1 || rec.LateDays != 10 ||
		rec.Overdue != 1 || rec.Disputed != 1 || rec.Repaid != 1 || rec.RepaidValue != 2*lakh || rec.Since != "2026-08-01" {
		t.Fatalf("%+v", rec)
	}
}

func TestSignals(t *testing.T) {
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	rcv := []model.Receivable{
		inv("R1", "buyer", 10*lakh, "2026-11-15", "2027-01-14", model.RcvAccepted, 7*lakh),
		inv("R2", "buyer2", 1*lakh, "2026-08-10", "2026-10-10", model.RcvAccepted, 0), // overdue, before the 30 days
		inv("R3", "buyer2", 6*lakh, "2026-11-10", "2027-01-10", model.RcvAccepted, 0),
	}
	in := SignalInput{MSME: "msme", AsOf: "2026-11-22", Now: now, Receivables: rcv,
		Refusals: []Refusal{
			{At: "2026-11-22T09:00:00Z", ReceivableID: "R1", Lender: "bankB", Code: "INSUFFICIENT_AVAILABLE"},
			{At: "2026-11-01T09:00:00Z", ReceivableID: "R1", Lender: "bankA", Code: "INSUFFICIENT_AVAILABLE"}, // too old
			{At: "2026-11-22T09:00:00Z", ReceivableID: "R1", Lender: "bankA", Code: "MVCC_READ_CONFLICT"},     // a lost race
			{At: "2026-11-22T09:00:00Z", ReceivableID: "elsewhere", Lender: "bankA", Code: "INSUFFICIENT_AVAILABLE"},
		},
		DeclaredTurnover: 15 * lakh}
	got := map[string]Signal{}
	for _, s := range Signals(in) {
		got[s.Code] = s
	}
	if s := got[SigOverClaims]; s.Severity != "WATCH" || s.Figures["refusals"] != 1 || s.Figures["lenders"] != 1 {
		t.Errorf("over-claims: %+v", s)
	}
	if s := got[SigTurnover]; s.Figures["issued"] != 17*lakh {
		t.Errorf("turnover: %+v", s)
	}
	if s := got[SigBuyerSpike]; s.Subject != "buyer2" || s.Figures["recent"] != 6*lakh {
		t.Errorf("spike: %+v", s)
	}
	if s := got[SigOverdue]; s.Figures["overdue"] != 1 {
		t.Errorf("overdue: %+v", s)
	}
	for _, s := range Signals(in) {
		for _, leak := range []string{"bankA", "bankB"} {
			if contains(s.Title+s.Detail+s.Subject, leak) {
				t.Errorf("signal %s names a lender: %+v", s.Code, s)
			}
		}
	}
	// Two refusals from two lenders is HIGH.
	in.Refusals = append(in.Refusals, Refusal{At: "2026-11-21T09:00:00Z", ReceivableID: "R3", Lender: "bankA", Code: "PLEDGE_EXCEEDS_AVAILABLE"})
	for _, s := range Signals(in) {
		if s.Code == SigOverClaims && (s.Severity != "HIGH" || s.Figures["lenders"] != 2) {
			t.Errorf("two lenders: %+v", s)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
