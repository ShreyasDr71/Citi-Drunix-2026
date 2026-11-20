package explain

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestMoney(t *testing.T) {
	for _, c := range []struct {
		minor int64
		ccy   string
		want  string
	}{
		{100000000, "INR", "₹10,00,000"},
		{30000000, "INR", "₹3,00,000"},
		{12345, "INR", "₹123.45"},
		{4000000, "USD", "US$40,000"},
		{0, "INR", "₹0"},
	} {
		if got := Money(c.minor, c.ccy); got != c.want {
			t.Errorf("Money(%d, %s) = %s, want %s", c.minor, c.ccy, got, c.want)
		}
	}
}

func facts() *Facts {
	f := &Facts{}
	f.Line("Invoice ALD/2026/00012: %s, due 2026-12-30.", f.M(100000000, "INR"))
	f.Line("Available %s; not shown to you %s; short by %s.", f.M(30000000, "INR"), f.M(70000000, "INR"), f.M(20000000, "INR"))
	f.Line("Export invoice: %s.", f.M(5000000, "USD"))
	return f
}

// Every figure must be one in the facts, however it is written.
func TestCheck(t *testing.T) {
	f := facts()
	ok := []string{
		"- Only ₹3,00,000 is available, so ₹5,00,000 cannot fit.", // ₹5,00,000 is not in these facts
	}
	if bad := Check(ok[0], f); !slices.Equal(bad, []string{"₹5,00,000"}) {
		t.Errorf("an amount not in the facts must be caught, got %v", bad)
	}
	for _, text := range []string{
		"- Only ₹3,00,000 is available; claims not shown to you total ₹7,00,000.",
		"- Only ₹3 lakh is available, ₹2 lakh short.",
		"- Rs 3,00,000 left of ₹10 lakh.",
		"- Invoice ALD/2026/00012 is due 2026-12-30.",
		"- The export invoice is US$50,000.",
		"- You could reserve up to 3 lakh instead.",
		"- Nothing in the years ahead changes this.", // "rs" inside a word is not rupees
	} {
		if bad := Check(text, f); len(bad) != 0 {
			t.Errorf("%q: unexpected %v", text, bad)
		}
	}
	for text, want := range map[string]string{
		"- You are ₹2.5 lakh short.":           "₹2.5 lakh",
		"- That is about 30% of the invoice.":  "30",
		"- It is due in 40 days.":              "40",
		"- Hedge US$10,000 instead.":           "US$10,000",
		"- ₹3,00,000 is in dollars US$300,000": "US$300,000",
		"- Total ₹13,00,000.":                  "₹13,00,000",
		"- It is due 2026-12-31.":              "2026-12-31",
		"- See invoice ALD/2026/00099.":        "ALD/2026/00099",
	} {
		if bad := Check(text, f); len(bad) != 1 || bad[0] != want {
			t.Errorf("%q: got %v, want [%s]", text, bad, want)
		}
	}
}

type fake struct {
	replies []string
	calls   int
}

func (f *fake) Model() string { return "fake" }
func (f *fake) Write(context.Context, string, string) (string, string, error) {
	r := f.replies[min(f.calls, len(f.replies)-1)]
	f.calls++
	return r, "fake", nil
}

func TestExplainChecksRetriesAndCaches(t *testing.T) {
	ctx := context.Background()
	w := &fake{replies: []string{"- Short by ₹9 lakh.", "- Only ₹3,00,000 is available.\n- You asked for more."}}
	s := New(w, Limits{})
	res, err := s.Explain(ctx, Refusal, facts(), "")
	if err != nil || w.calls != 2 || len(res.Points) != 2 || res.Points[0] != "Only ₹3,00,000 is available." {
		t.Fatalf("a bad first reply is retried once: %+v %v calls=%d", res, err, w.calls)
	}
	again, err := s.Explain(ctx, Refusal, facts(), "")
	if err != nil || !again.Cached || w.calls != 2 {
		t.Fatalf("the same facts are answered from the cache: %+v %v", again, err)
	}

	w = &fake{replies: []string{"- Short by ₹9 lakh."}}
	if _, err := New(w, Limits{}).Explain(ctx, Portfolio, facts(), ""); !errors.Is(err, ErrUnchecked) || w.calls != 2 {
		t.Fatalf("two bad replies are never shown: %v calls=%d", err, w.calls)
	}
}

func TestLimits(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	s := New(&fake{replies: []string{"- Fine."}}, Limits{PerHour: 2, PerDay: 3})
	s.now = func() time.Time { return now }
	one := func(i int, addr string) error {
		f := &Facts{}
		f.Line("case %d", i) // different facts each time: no cache hits
		_, err := s.Explain(ctx, Portfolio, f, addr)
		return err
	}
	if one(1, "1.2.3.4") != nil || one(2, "1.2.3.4") != nil {
		t.Fatal("within the hourly allowance")
	}
	if !errors.Is(one(3, "1.2.3.4"), ErrLimit) {
		t.Fatal("a third call in the hour from one address is refused")
	}
	if one(4, "") != nil {
		t.Fatal("the operator has no hourly limit")
	}
	if !errors.Is(one(5, "5.6.7.8"), ErrLimit) {
		t.Fatal("the daily total covers everyone")
	}
	now = now.Add(24 * time.Hour)
	if one(6, "5.6.7.8") != nil {
		t.Fatal("the daily total resets each day")
	}
}
