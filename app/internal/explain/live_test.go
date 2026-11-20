package explain

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLive calls the real models with the demo's two refusals (scenario 2,
// and scenario 3 with rupee equivalents). It runs only when
// OPENROUTER_API_KEY is set, so CI never calls out:
//
//	OPENROUTER_API_KEY=... go test -run TestLive -v ./internal/explain/
func TestLive(t *testing.T) {
	key := os.Getenv("OPENROUTER_API_KEY")
	if key == "" {
		t.Skip("OPENROUTER_API_KEY not set")
	}
	inr, usd := &Facts{}, &Facts{}

	inr.Line("Participant: BankB, lender, in the BankB organisation.")
	inr.Line("Today: 2026-11-21. Ledger block: 42.")
	inr.Line("You tried to reserve financing of %s on invoice R1.", inr.M(50000000, "INR"))
	inr.Line("The network refused it with code INSUFFICIENT_AVAILABLE: the amount is more than is still available on the invoice")
	inr.Line("Figures as the ledger stands now:")
	inr.Line("Invoice R1: from Aldermann Brakes to Rhenvale Motors, %s, accepted, issued 2026-11-01, due 2026-12-30.", inr.M(100000000, "INR"))
	inr.Line("  Claimable value %s; already claimed %s; available %s.", inr.M(100000000, "INR"), inr.M(70000000, "INR"), inr.M(30000000, "INR"))
	inr.Line("  Claims not shown to you (financing or charges): %s in total.", inr.M(70000000, "INR"))
	inr.Line("Your request was larger than what is available by %s. The most that can be claimed now is %s.", inr.M(20000000, "INR"), inr.M(30000000, "INR"))

	usd.Line("Participant: BankB, lender, in the BankB organisation.")
	usd.Line("Today: 2026-11-21. Ledger block: 50.")
	usd.Line("You tried to book an FX hedge of %s on invoice R3.", usd.M(3_000_000, "USD"))
	usd.Line("The network refused it with code HEDGE_EXCEEDS_EXPOSURE: hedges across all banks would exceed the invoice's foreign-currency exposure")
	usd.Line("Figures as the ledger stands now:")
	usd.Line("Invoice R3: from Lucerna Knitwear to Harborline Apparel, %s, accepted, issued 2026-11-01, due 2027-01-30.", usd.M(5_000_000, "USD"))
	usd.Line("  FX exposure %s; hedged %s; unhedged %s.", usd.M(5_000_000, "USD"), usd.M(4_000_000, "USD"), usd.M(1_000_000, "USD"))
	usd.Line("  Reference rate %s per %s, attested by the network's rate desk on 2026-11-21. At that rate, indicatively: invoice about %s; hedged about %s; unhedged about %s. This is the public reference rate, not any bank's hedge price.",
		usd.M(8325, "INR"), usd.M(100, "USD"), usd.M(416_300_000, "INR"), usd.M(333_000_000, "INR"), usd.M(83_300_000, "INR"))
	usd.Line("  Hedges not shown to you: %s in total.", usd.M(4_000_000, "USD"))
	usd.Line("Your request was larger than what is available by %s. The most that can be claimed now is %s.", usd.M(2_000_000, "USD"), usd.M(1_000_000, "USD"))
	usd.Line("At the reference rate, the excess is about %s and what is available is about %s (indicative).", usd.M(166_500_000, "INR"), usd.M(83_300_000, "INR"))

	s := New(NewOpenRouter(key, os.Getenv("AI_MODEL")), Limits{})
	for name, f := range map[string]*Facts{"scenario 2": inr, "scenario 3": usd} {
		start := time.Now()
		res, err := s.Explain(context.Background(), Refusal, f, "")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		t.Logf("%s, %s in %s:", name, res.Model, time.Since(start).Round(100*time.Millisecond))
		for _, p := range res.Points {
			t.Logf("  - %s", p)
		}
	}
}
