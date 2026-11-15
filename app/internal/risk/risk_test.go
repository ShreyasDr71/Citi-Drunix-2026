package risk

import (
	"testing"
)

const lakh = 100_000 * 100 // ₹1 lakh in paise

func base() Input {
	return Input{
		MSMEID: "msme", AsOf: "2026-11-15", LedgerBlock: 10,
		Buyers: []Buyer{
			{ID: "b1", Name: "Buyer One", Group: "g1", Sector: "Auto", Tier: "A"},
			{ID: "b2", Name: "Buyer Two", Group: "g2", Sector: "Farm", Tier: "B"},
			{ID: "b3", Name: "Buyer Three", Group: "g3", Sector: "Rail", Tier: "A"},
			{ID: "us", Name: "Overseas", Group: "gus", Sector: "Apparel", Tier: "A"},
		},
		Receivables: []Receivable{
			{ID: "R1", BuyerID: "b1", Status: "ACCEPTED", Ccy: "INR", Amount: 10 * lakh, Available: 10 * lakh, IssueDate: "2026-11-01", DueDate: "2026-12-15"},
			{ID: "R2", BuyerID: "b2", Status: "ACCEPTED", Ccy: "INR", Amount: 10 * lakh, Available: 10 * lakh, IssueDate: "2026-11-01", DueDate: "2026-12-15"},
			{ID: "R3", BuyerID: "b3", Status: "ACCEPTED", Ccy: "INR", Amount: 10 * lakh, Available: 10 * lakh, IssueDate: "2026-11-01", DueDate: "2026-12-15"},
		},
		RatesMicros: map[string]int64{"USD": 83_250_000},
		Params:      DefaultParams(),
	}
}

func usd(in *Input, hedged int64) {
	in.Receivables = append(in.Receivables, Receivable{ID: "R9", BuyerID: "us", Status: "ACCEPTED", Ccy: "USD",
		Amount: 12_000_00, Available: 12_000_00, Hedged: hedged, IssueDate: "2026-11-01", DueDate: "2027-01-15", RealisationDue: "2027-08-01"})
}

func est(t *testing.T, in Input) Result {
	t.Helper()
	r := Estimate(in)
	if r.Estimate < 0 || r.Estimate > r.LedgerAvailable || r.Estimate > r.ModelCapacity {
		t.Fatalf("estimate %d out of bounds (model %d, ledger %d)", r.Estimate, r.ModelCapacity, r.LedgerAvailable)
	}
	// The waterfall's last total is the estimate, and every running total
	// it states is the sum of the steps before it.
	var run int64
	for i, s := range r.Waterfall {
		if s.Total {
			if i > 0 && s.Amount != run {
				t.Fatalf("waterfall %q states %d, steps sum to %d", s.Label, s.Amount, run)
			}
			run = s.Amount
			continue
		}
		run += s.Amount
	}
	if last := r.Waterfall[len(r.Waterfall)-1]; last.Amount != r.Estimate {
		t.Fatalf("waterfall ends at %d, estimate %d", last.Amount, r.Estimate)
	}
	for _, x := range append(append([]Reason{}, r.Reasons...), r.Review...) {
		if _, ok := Codes[x.Code]; !ok {
			t.Fatalf("uncatalogued code %s", x.Code)
		}
	}
	return r
}

func has(r Result, code string) bool {
	for _, x := range append(append([]Reason{}, r.Reasons...), r.Review...) {
		if x.Code == code {
			return true
		}
	}
	for _, l := range r.Lines {
		for _, c := range l.Codes {
			if c == code {
				return true
			}
		}
	}
	return false
}

func TestDeterministic(t *testing.T) {
	a, b := est(t, base()), est(t, base())
	if a.ResultHash != b.ResultHash || a.InputsHash != b.InputsHash || a.Estimate != b.Estimate {
		t.Fatal("same inputs gave different results")
	}
	if a.Estimate == 0 || a.Status == "" || a.Disclaimer == "" {
		t.Fatalf("unexpected result %+v", a)
	}
}

// Each change below may only move the estimate in one direction.
func TestDirections(t *testing.T) {
	ref := est(t, base()).Estimate
	lower := func(name string, mut func(*Input), code string) {
		t.Helper()
		in := base()
		mut(&in)
		r := est(t, in)
		if r.Estimate >= ref {
			t.Errorf("%s: estimate %d, want below %d", name, r.Estimate, ref)
		}
		if code != "" && !has(r, code) {
			t.Errorf("%s: no %s", name, code)
		}
	}
	lower("disputed", func(in *Input) { in.Receivables[0].Status = "DISPUTED" }, "DISPUTED_EXCLUDED")
	lower("overdue", func(in *Input) { in.Receivables[0].DueDate = "2026-11-01" }, "OVERDUE_EXCLUDED")
	lower("payment pending", func(in *Input) { in.Receivables[0].PaymentPending = true }, "PAYMENT_PENDING_EXCLUDED")
	lower("tier C", func(in *Input) { in.Buyers[0].Tier = "C" }, "BUYER_TIER_C")
	lower("unrated", func(in *Input) { in.Buyers[0].Tier = "" }, "BUYER_UNRATED")
	lower("long tenor", func(in *Input) { in.Receivables[0].DueDate = "2027-06-30" }, "LONG_TENOR")
	lower("financed", func(in *Input) { in.Receivables[0].Financed, in.Receivables[0].Available = 4*lakh, 6*lakh }, "EXISTING_FINANCING")
	lower("pledged", func(in *Input) { in.Receivables[0].Pledged, in.Receivables[0].Available = 4*lakh, 6*lakh }, "PLEDGED_VALUE")
	lower("late payer", func(in *Input) {
		in.Receivables = append(in.Receivables, Receivable{ID: "R0", BuyerID: "b1", Status: "PAID", Ccy: "INR", Amount: lakh,
			IssueDate: "2026-06-01", DueDate: "2026-07-01", PaidAt: "2026-08-20"})
	}, "MSMED_LATE_PAYER")
	lower("group contagion", func(in *Input) {
		in.Receivables = append(in.Receivables, Receivable{ID: "R4", BuyerID: "b1", Status: "ACCEPTED", Ccy: "INR", Amount: lakh, Available: lakh,
			IssueDate: "2026-10-01", DueDate: "2026-11-10"})
	}, "BUYER_GROUP_HAS_OVERDUE")
	lower("stress default", func(in *Input) { in.Stress.DefaultLargestGroup = true }, "STRESS_BUYER_DEFAULT")
	lower("stress sector", func(in *Input) { in.Stress.SectorShockBps = 1500 }, "STRESS_SECTOR_SHOCK")

	// Guarantees only raise it; withdrawing them by stress gives it back.
	in := base()
	in.Guarantees = []Guarantee{{ID: "G1", Remaining: 3 * lakh, ExpiresOn: "2027-06-30"}}
	g := est(t, in)
	if g.Estimate <= ref || !has(g, "GUARANTEE_UPLIFT") {
		t.Errorf("guarantee: %d, want above %d", g.Estimate, ref)
	}
	in.Stress.GuarantorUnavailable = true
	if s := est(t, in); s.Estimate != ref {
		t.Errorf("guarantor unavailable: %d, want %d", s.Estimate, ref)
	}
}

func TestFX(t *testing.T) {
	un := base()
	usd(&un, 0)
	u := est(t, un)
	if !has(u, "UNHEDGED_FX_EXPOSURE") || has(u, "HEDGE_OFFSET") {
		t.Fatal("unhedged invoice should carry only the volatility haircut")
	}
	half, full := base(), base()
	usd(&half, 6_000_00)
	usd(&full, 12_000_00)
	h, f := est(t, half), est(t, full)
	if !(u.Estimate < h.Estimate && h.Estimate < f.Estimate) {
		t.Fatalf("hedging must raise the estimate: unhedged %d, half %d, full %d", u.Estimate, h.Estimate, f.Estimate)
	}
	if !has(h, "HEDGE_OFFSET") || has(f, "UNHEDGED_FX_EXPOSURE") {
		t.Fatal("hedge codes wrong")
	}
	// INR stress: +5% is worse than none, +10% worse than +5%.
	prev := u.Estimate
	for _, bps := range []int64{500, 1000} {
		in := base()
		usd(&in, 0)
		in.Stress.INRAppreciationBps = bps
		r := est(t, in)
		if r.Estimate >= prev || !has(r, "STRESS_INR_APPRECIATION") {
			t.Fatalf("INR +%d bps: %d, want below %d", bps, r.Estimate, prev)
		}
		prev = r.Estimate
	}
	// Realisation deadline: near adds a haircut, passed excludes.
	near := base()
	usd(&near, 0)
	near.Receivables[3].RealisationDue = "2026-12-01"
	if r := est(t, near); r.Estimate >= u.Estimate || !has(r, "REALISATION_DEADLINE_NEAR") {
		t.Fatalf("realisation near: %d", r.Estimate)
	}
	gone := base()
	usd(&gone, 0)
	gone.Receivables[3].RealisationDue = "2026-11-01"
	if r := est(t, gone); r.Estimate >= u.Estimate || !has(r, "REALISATION_DEADLINE_PASSED") {
		t.Fatalf("realisation passed: %d", r.Estimate)
	}
	// No rate: the invoice is simply not valued.
	norate := base()
	usd(&norate, 0)
	norate.RatesMicros = nil
	if r := est(t, norate); r.Estimate != est(t, base()).Estimate {
		t.Fatalf("no rate: %d", r.Estimate)
	}
}

func TestCapsAndFlags(t *testing.T) {
	in := base()
	in.Receivables = in.Receivables[:1] // one buyer: cap and concentration bite
	r := est(t, in)
	if !has(r, "CONCENTRATION_CAP") || !has(r, "HIGH_CONCENTRATION") || !has(r, "SINGLE_GROUP_DEPENDENCE") {
		t.Fatalf("single-buyer portfolio: %+v", r.Reasons)
	}
	if r.Status != "REVIEW_REQUIRED" {
		t.Fatalf("status %s", r.Status)
	}
	// The ledger caps the estimate even if the model would allow more.
	in = base()
	in.Guarantees = []Guarantee{{ID: "G1", Remaining: 100 * lakh, ExpiresOn: "2026-11-20"}}
	for i := range in.Receivables {
		in.Receivables[i].Available = lakh
		in.Receivables[i].Reserved = in.Receivables[i].Amount - lakh
	}
	r = est(t, in)
	if r.Estimate != 3*lakh && r.Estimate != r.ModelCapacity {
		t.Fatalf("ledger cap: estimate %d, ledger %d, model %d", r.Estimate, r.LedgerAvailable, r.ModelCapacity)
	}
	if !has(r, "GUARANTEE_EXPIRING") {
		t.Fatal("expiring guarantee not flagged")
	}
	// Registered-only invoices count for nothing.
	in = base()
	for i := range in.Receivables {
		in.Receivables[i].Status = "REGISTERED"
	}
	if r := est(t, in); r.Estimate != 0 || r.Status != "NO_CAPACITY" || !has(r, "NOT_ACCEPTED") {
		t.Fatalf("unaccepted: %+v", r)
	}
	// MSMED terms over 45 days are flagged.
	in = base()
	in.Receivables[0].DueDate = "2027-01-30"
	if r := est(t, in); !has(r, "MSMED_TERMS_OVER_45_DAYS") {
		t.Fatal("terms over 45 days not flagged")
	}
}

func TestFormatINR(t *testing.T) {
	for in, want := range map[int64]string{0: "₹0", 100: "₹1", 12345678900: "₹12,34,56,789", -150000: "-₹1,500"} {
		if got := FormatINR(in); got != want {
			t.Errorf("FormatINR(%d)=%s want %s", in, got, want)
		}
	}
}
