// Package explain writes short plain-language explanations for one
// participant: why a write was refused, and a summary of their position.
//
// It is advisory and sits outside every decision. The ledger's rules decide;
// this package only puts what they decided into words. Three properties keep
// it honest:
//
//  1. Need-to-know. The model is given Facts that the API builds from the
//     same filtered view the participant's screen shows, and nothing else.
//     It cannot reveal a competitor's claim because it never receives one.
//  2. No arithmetic by the model. Every figure, total and shortfall is
//     computed here, in integer minor units, and given to the model as text.
//  3. A number check. Every amount and number in the reply must be one that
//     was in the facts; a reply that states any other is not shown.
package explain

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Facts is what the model is given: plain lines, built only from what one
// participant can already see. Every amount added through M is recorded, so
// Check can refuse a reply that states any other amount.
type Facts struct {
	lines []string
	money map[fig]bool
}

type fig struct {
	ccy   string
	minor int64
}

// Line adds one line of facts.
func (f *Facts) Line(format string, args ...any) {
	f.lines = append(f.lines, fmt.Sprintf(format, args...))
}

// M formats an amount in minor units the way the UI does (₹10,00,000;
// US$40,000) and records it as a figure the reply may state.
func (f *Facts) M(minor int64, ccy string) string {
	if f.money == nil {
		f.money = map[fig]bool{}
	}
	f.money[fig{ccy, minor}] = true
	return Money(minor, ccy)
}

// String is the facts as the model sees them.
func (f *Facts) String() string { return strings.Join(f.lines, "\n") }

// Money formats minor units as the UI's money() does: Indian digit grouping
// for rupees, Western for dollars, paise or cents only when not zero.
func Money(minor int64, ccy string) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	major, frac := minor/100, minor%100
	var body string
	switch ccy {
	case "INR":
		body = "₹" + groupIndian(strconv.FormatInt(major, 10))
	case "USD":
		body = "US$" + groupWestern(strconv.FormatInt(major, 10))
	default:
		body = ccy + " " + groupWestern(strconv.FormatInt(major, 10))
	}
	if frac != 0 {
		body += fmt.Sprintf(".%02d", frac)
	}
	if neg {
		body = "−" + body
	}
	return body
}

// groupIndian groups digits as 12,34,567.
func groupIndian(s string) string {
	if len(s) <= 3 {
		return s
	}
	head, out := s[:len(s)-3], ","+s[len(s)-3:]
	for len(head) > 2 {
		out = "," + head[len(head)-2:] + out
		head = head[:len(head)-2]
	}
	return head + out
}

// groupWestern groups digits as 1,234,567.
func groupWestern(s string) string {
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// ---------------------------------------------------------------------------
// the number check

var (
	// moneyRe finds an amount written with a currency (₹3,00,000; Rs 3 lakh;
	// INR 300000; US$10,000; $10k) or as lakh or crore with no symbol.
	moneyRe = regexp.MustCompile(`(?i)(₹|\brs\.?|\binr\b|\bus\$|\busd\b|\$)\s?(\d[\d,]*(?:\.\d+)?)(?:\s?(lakhs?|crores?|million|thousand|k)\b)?|(\d[\d,]*(?:\.\d+)?)\s?(lakhs?|crores?)\b`)
	// dateRe finds a date, with or without a time.
	dateRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}(?::\d{2})?Z?)?`)
	// idRe finds an identifier: letters and digits together, such as an
	// invoice number (ALD/2026/00012) or a claim ID.
	idRe = regexp.MustCompile(`[\w/.-]*(?:[A-Za-z][\w/.-]*\d|\d[\w/.-]*[A-Za-z])[\w/.-]*`)
	// numRe finds any other number.
	numRe = regexp.MustCompile(`\d[\d,]*(?:\.\d+)?`)
)

// tokens removes the dates and identifiers in text, returning them and what
// is left. A date or ID is matched whole, so the 30 in 2026-12-30 does not
// make "30%" acceptable.
func tokens(text string) (map[string]bool, string) {
	seen := map[string]bool{}
	take := func(m string) string {
		seen[strings.TrimRight(m, ".-/")] = true
		return " "
	}
	text = dateRe.ReplaceAllStringFunc(text, func(m string) string { seen[m[:10]] = true; return take(m) })
	return seen, idRe.ReplaceAllStringFunc(text, take)
}

var units = map[string]int64{"": 1, "k": 1_000, "thousand": 1_000, "lakh": 100_000, "crore": 10_000_000, "million": 1_000_000}

// Check returns every amount or number in text that the facts do not
// contain. An empty result means the reply may be shown.
func Check(text string, f *Facts) []string {
	var bad []string
	rest := moneyRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := moneyRe.FindStringSubmatch(m)
		sym, num, unit := sub[1], sub[2], sub[3]
		if num == "" { // the bare "3 lakh" form
			sym, num, unit = "₹", sub[4], sub[5]
		}
		ccy := "INR"
		if strings.Contains(sym, "$") || strings.EqualFold(sym, "usd") {
			ccy = "USD"
		}
		minor, ok := toMinor(num, strings.TrimSuffix(strings.ToLower(unit), "s"))
		if !ok || !f.money[fig{ccy, minor}] {
			bad = append(bad, strings.TrimSpace(m))
		}
		return " "
	})
	knownTok, factRest := tokens(f.String())
	gotTok, rest := tokens(rest)
	for t := range gotTok {
		if !knownTok[t] {
			bad = append(bad, t)
		}
	}
	known := map[string]bool{}
	for _, n := range numRe.FindAllString(factRest, -1) {
		known[strings.ReplaceAll(n, ",", "")] = true
	}
	for _, n := range numRe.FindAllString(rest, -1) {
		if !known[strings.ReplaceAll(n, ",", "")] {
			bad = append(bad, n)
		}
	}
	return bad
}

// toMinor converts "3,00,000" or "1.5" with a unit ("lakh") to minor units,
// exactly. A value that is not a whole number of minor units fails.
func toMinor(num, unit string) (int64, bool) {
	mult, ok := units[unit]
	if !ok {
		return 0, false
	}
	whole, frac, _ := strings.Cut(strings.ReplaceAll(num, ",", ""), ".")
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, false
	}
	total := w * mult * 100
	if frac != "" {
		// frac/10^len(frac) * mult * 100 must be a whole number.
		fv, err := strconv.ParseInt(frac, 10, 64)
		if err != nil {
			return 0, false
		}
		den := int64(1)
		for range len(frac) {
			den *= 10
		}
		if (fv*mult*100)%den != 0 {
			return 0, false
		}
		total += fv * mult * 100 / den
	}
	return total, true
}
