// Package risk computes the Capacity Estimate: an indicative, deterministic,
// rules-based estimate of how much more receivable financing an MSME's
// portfolio could support under stated assumptions (B11, B12, D8).
//
// It is NOT a credit decision, a limit, a sanction or an offer (L8). It is
// uncalibrated; every parameter is illustrative and shown. It never uses AI:
// every step is a stated rule with a plain-language reason, and the same
// inputs always give the same result, which the hashes let anyone re-check.
//
// Method (CJ-CAP 2.0), all in integer paise and basis points:
//  1. Live invoices are those accepted and unpaid. Unaccepted, disputed,
//     overdue, payment-pending and realisation-lapsed invoices count for
//     nothing.
//  2. Foreign-currency invoices are valued in INR at the attested reference
//     rate (under the INR stress tests, at a lower rate).
//  3. Each live invoice gets a haircut: buyer tier, long tenor, buyer group
//     with an overdue invoice, a buyer that pays micro and small suppliers
//     late (MSMED Act §15: at most 45 days by agreement, 15 days without
//     one; medium enterprises are not covered), an approaching realisation
//     deadline, and, for foreign
//     currency, a volatility haircut on the unhedged part; the hedged part
//     gets most of that back (hedge offset).
//  4. No buyer group may supply more than 40% of lendable value; a
//     concentrated portfolio, or one dominated by a sector, takes a penalty.
//  5. Unallocated guarantee cover offsets haircuts, bounded by them.
//  6. What is already financed, reserved or hypothecated on the ledger comes
//     off. (PLEDGE claims model a charge by hypothecation: receivables are
//     not goods, so they cannot be pledged in the Contract Act sense.)
//  7. The estimate never exceeds what the ledger itself would still accept.
package risk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"time"
)

// ModelVersion changes whenever a rule or default changes.
const ModelVersion = "CJ-CAP-2.0.0"

// Disclaimer is attached to every result (L8).
const Disclaimer = "Indicative estimate from simulated data under stated assumptions. Not a credit decision, limit, sanction or offer of finance. The model is uncalibrated."

// Params are the model's assumptions. Defaults are illustrative.
type Params struct {
	TierHaircutBps       map[string]int64 `json:"tierHaircutBps"`
	UnratedHaircutBps    int64            `json:"unratedHaircutBps"`
	LongTenorDays        int              `json:"longTenorDays"`
	LongTenorAddBps      int64            `json:"longTenorAddBps"`
	OverdueContagionBps  int64            `json:"overdueContagionBps"`
	LatePayerDays        int              `json:"latePayerDays"` // MSMED Act: 45
	LatePayerAddBps      int64            `json:"latePayerAddBps"`
	MaxGroupShareBps     int64            `json:"maxGroupShareBps"`
	HHIPenaltyThreshold  int64            `json:"hhiPenaltyThreshold"`
	HHIPenaltyBps        int64            `json:"hhiPenaltyBps"`
	SectorShareThreshold int64            `json:"sectorShareThresholdBps"`
	SectorPenaltyBps     int64            `json:"sectorPenaltyBps"`
	GuarantorHaircutBps  int64            `json:"guarantorHaircutBps"`
	MinHaircutBps        int64            `json:"minHaircutBps"`
	FXHaircutBps         int64            `json:"fxHaircutBps"`   // on unhedged foreign-currency value
	HedgeOffsetBps       int64            `json:"hedgeOffsetBps"` // share of the FX haircut a hedge gives back
	RealisationWarnDays  int              `json:"realisationWarnDays"`
	RealisationNearBps   int64            `json:"realisationNearBps"`
	ReviewOverdueShare   int64            `json:"reviewOverdueShareBps"`
	ReviewGroupShare     int64            `json:"reviewGroupShareBps"`
	GuaranteeExpiryDays  int              `json:"guaranteeExpiryWarnDays"`
}

// DefaultParams are CJ-CAP-2.0.0's illustrative defaults.
func DefaultParams() Params {
	return Params{
		TierHaircutBps:    map[string]int64{"A": 1000, "B": 2000, "C": 3500},
		UnratedHaircutBps: 4000, LongTenorDays: 90, LongTenorAddBps: 500, OverdueContagionBps: 1500,
		LatePayerDays: 45, LatePayerAddBps: 1000,
		MaxGroupShareBps: 4000, HHIPenaltyThreshold: 2500, HHIPenaltyBps: 500,
		SectorShareThreshold: 6000, SectorPenaltyBps: 500, GuarantorHaircutBps: 1000, MinHaircutBps: 500,
		FXHaircutBps: 1000, HedgeOffsetBps: 8000, RealisationWarnDays: 30, RealisationNearBps: 1000,
		ReviewOverdueShare: 2000, ReviewGroupShare: 5000, GuaranteeExpiryDays: 30,
	}
}

// Buyer attributes are model inputs held by the estimating party, not
// ledger facts.
type Buyer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Group  string `json:"group"`
	Sector string `json:"sector"`
	Tier   string `json:"tier"`
}

// Receivable is the ledger view of one of the MSME's invoices.
type Receivable struct {
	ID             string `json:"id"`
	BuyerID        string `json:"buyerId"`
	Status         string `json:"status"` // REGISTERED, ACCEPTED, DISPUTED, PAID, CANCELLED
	Ccy            string `json:"ccy"`
	Amount         int64  `json:"amount"`    // minor units of Ccy
	Available      int64  `json:"available"` // ledger-enforced eligible value still unclaimed
	Financed       int64  `json:"financed"`  // ACTIVE financing outstanding
	Reserved       int64  `json:"reserved"`  // RESERVED financing outstanding
	Pledged        int64  `json:"pledged"`   // ACTIVE pledges outstanding
	Hedged         int64  `json:"hedged"`    // hedges outstanding (foreign currency only)
	IssueDate      string `json:"issueDate"`
	DueDate        string `json:"dueDate"`
	PaidAt         string `json:"paidAt,omitempty"` // YYYY-MM-DD
	PaymentPending bool   `json:"paymentPending"`
	RealisationDue string `json:"realisationDue,omitempty"`
}

// Guarantee is unallocated cover usable for this MSME.
type Guarantee struct {
	ID        string `json:"id"`
	Remaining int64  `json:"remaining"` // paise
	ExpiresOn string `json:"expiresOn"` // YYYY-MM-DD
}

// Stress switches scenario overlays on. Each can only lower the estimate.
type Stress struct {
	DefaultLargestGroup  bool  `json:"defaultLargestGroup"`
	SectorShockBps       int64 `json:"sectorShockBps"`
	GuarantorUnavailable bool  `json:"guarantorUnavailable"`
	INRAppreciationBps   int64 `json:"inrAppreciationBps"` // e.g. 500 = INR +5% against every currency
}

// Input is everything the estimate depends on.
type Input struct {
	MSMEID      string           `json:"msmeId"`
	AsOf        string           `json:"asOf"` // YYYY-MM-DD
	LedgerBlock uint64           `json:"ledgerBlock"`
	Receivables []Receivable     `json:"receivables"`
	Buyers      []Buyer          `json:"buyers"`
	Guarantees  []Guarantee      `json:"guarantees"`
	RatesMicros map[string]int64 `json:"ratesMicros"` // ccy -> INR per unit x 1e6
	Params      Params           `json:"params"`
	Stress      Stress           `json:"stress"`
}

// Line explains one invoice.
type Line struct {
	ReceivableID string   `json:"receivableId"`
	BuyerID      string   `json:"buyerId"`
	Group        string   `json:"group"`
	Sector       string   `json:"sector"`
	Status       string   `json:"status"`
	Ccy          string   `json:"ccy"`
	OpenINR      int64    `json:"openInr"`
	HaircutBps   int64    `json:"haircutBps"`
	Lendable     int64    `json:"lendable"`
	ExistingINR  int64    `json:"existingInr"`
	Excluded     bool     `json:"excluded"`
	Codes        []string `json:"codes"`
}

// Step is one row of the waterfall.
type Step struct {
	Label  string `json:"label"`
	Amount int64  `json:"amount"`
	Total  bool   `json:"total"`
	Code   string `json:"code,omitempty"`
}

// Reason is one reason code with its effect in paise (0 if informational).
type Reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Impact  int64  `json:"impact"`
}

// Exposure summarises a buyer group or sector.
type Exposure struct {
	Name     string `json:"name"`
	Open     int64  `json:"open"`
	ShareBps int64  `json:"shareBps"`
}

// Result is the full, inspectable estimate.
type Result struct {
	ModelVersion    string     `json:"modelVersion"`
	MSMEID          string     `json:"msmeId"`
	AsOf            string     `json:"asOf"`
	LedgerBlock     uint64     `json:"ledgerBlock"`
	Estimate        int64      `json:"estimate"`
	ModelCapacity   int64      `json:"modelCapacity"`
	LedgerAvailable int64      `json:"ledgerAvailable"`
	OpenFace        int64      `json:"openFace"`
	Lendable        int64      `json:"lendable"`
	ExistingUse     int64      `json:"existingUse"`
	HHI             int64      `json:"hhi"`
	Groups          []Exposure `json:"groups"`
	Sectors         []Exposure `json:"sectors"`
	Lines           []Line     `json:"lines"`
	Waterfall       []Step     `json:"waterfall"`
	Reasons         []Reason   `json:"reasons"`
	Review          []Reason   `json:"review"`
	Status          string     `json:"status"` // INDICATIVE | REVIEW_REQUIRED | NO_CAPACITY
	InputsHash      string     `json:"inputsHash"`
	ResultHash      string     `json:"resultHash"`
	Disclaimer      string     `json:"disclaimer"`
}

// Codes is every reason and review code with what it means.
var Codes = map[string]string{
	"NOT_ACCEPTED":                 "The buyer has not accepted the invoice; it counts for nothing.",
	"DISPUTED_EXCLUDED":            "The buyer disputes the invoice; it counts for nothing.",
	"OVERDUE_EXCLUDED":             "The invoice is past its due date; it counts for nothing.",
	"PAYMENT_PENDING_EXCLUDED":     "Payment has been reported and awaits confirmation; the invoice counts for nothing.",
	"REALISATION_DEADLINE_PASSED":  "Export proceeds were not realised by the deadline; the invoice counts for nothing.",
	"REALISATION_DEADLINE_NEAR":    "The export realisation deadline is near; extra haircut.",
	"STRESS_BUYER_DEFAULT":         "Stress: the largest buyer group is treated as defaulting.",
	"OVERDUE_OR_DISPUTED_EXCLUDED": "Total value excluded as overdue, disputed, pending or lapsed.",
	"BUYER_TIER_A":                 "Buyer tier A haircut.",
	"BUYER_TIER_B":                 "Buyer tier B haircut.",
	"BUYER_TIER_C":                 "Buyer tier C haircut.",
	"BUYER_UNRATED":                "The buyer has no tier; the highest haircut applies.",
	"LONG_TENOR":                   "More than the long-tenor threshold until due; extra haircut.",
	"BUYER_GROUP_HAS_OVERDUE":      "Another invoice of the same buyer group is overdue; extra haircut.",
	"MSMED_LATE_PAYER":             "The buyer has paid, or still owes, a micro or small supplier's invoice beyond 45 days, the most the MSMED Act (§15) allows even by agreement; extra haircut.",
	"MSMED_TERMS_OVER_45_DAYS":     "The agreed credit period is over 45 days, longer than the MSMED Act allows for micro and small suppliers.",
	"UNHEDGED_FX_EXPOSURE":         "The unhedged part of a foreign-currency invoice takes a volatility haircut.",
	"HEDGED_FX_RESIDUAL":           "A fully hedged foreign-currency invoice keeps a small residual volatility haircut.",
	"HEDGE_OFFSET":                 "The hedged part of a foreign-currency invoice gets most of the volatility haircut back.",
	"STRESS_INR_APPRECIATION":      "Stress: INR appreciates, so foreign-currency invoices are worth less in rupees.",
	"STRESS_SECTOR_SHOCK":          "Stress: the largest sector takes an extra haircut.",
	"CONCENTRATION_CAP":            "One buyer group would supply more than its maximum share; the excess is not counted.",
	"HIGH_CONCENTRATION":           "The buyer-group concentration index is high; portfolio haircut.",
	"SECTOR_CONCENTRATION":         "One sector dominates open invoices; portfolio haircut.",
	"GUARANTEE_UPLIFT":             "Unallocated guarantee cover offsets haircuts, bounded by them.",
	"STRESS_GUARANTOR_UNAVAILABLE": "Stress: guarantee cover is ignored.",
	"EXISTING_FINANCING":           "Already financed or reserved on the shared ledger.",
	"PLEDGED_VALUE":                "Already hypothecated as security on the shared ledger.",
	"LEDGER_AVAILABILITY_CAP":      "The estimate cannot exceed what the shared ledger would still accept.",
	"NETWORK_AVAILABILITY_LIMIT":   "This invoice's lendable value is limited to what the ledger shows available.",
	// Review flags.
	"GUARANTEE_EXPIRING":      "A guarantee expires soon.",
	"HIGH_OVERDUE_SHARE":      "A large share of open invoices is overdue.",
	"SINGLE_GROUP_DEPENDENCE": "One buyer group is most of the portfolio.",
	"OPEN_DISPUTE":            "An invoice is disputed.",
	"UNCONFIRMED_PAYMENT":     "A payment is reported but not yet confirmed.",
	"BUYER_PAYS_LATE":         "A buyer pays micro or small suppliers beyond 45 days.",
}

func pct(bps int64) string { return fmt.Sprintf("%.1f%%", float64(bps)/100) }

// applyBps is v x bps / 10,000, exact for any int64 v.
func applyBps(v, bps int64) int64 {
	r := new(big.Int).Mul(big.NewInt(v), big.NewInt(bps))
	return r.Quo(r, big.NewInt(10000)).Int64()
}

func day(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	return t, err == nil
}

func daysBetween(from, to string) (int, bool) {
	a, ok1 := day(from)
	b, ok2 := day(to)
	if !ok1 || !ok2 {
		return 0, false
	}
	return int(b.Sub(a).Hours() / 24), true
}

// inr converts minor units to paise at micros (rounding down).
func inr(minor, micros int64) int64 {
	r := new(big.Int).Mul(big.NewInt(minor), big.NewInt(micros))
	return r.Quo(r, big.NewInt(1_000_000)).Int64()
}

// Estimate computes the Capacity Estimate.
func Estimate(in Input) Result {
	p := in.Params
	res := Result{ModelVersion: ModelVersion, MSMEID: in.MSMEID, AsOf: in.AsOf, LedgerBlock: in.LedgerBlock,
		Disclaimer: Disclaimer, Lines: []Line{}, Reasons: []Reason{}, Review: []Reason{}}

	buyers := map[string]Buyer{}
	for _, b := range in.Buyers {
		if b.Group == "" {
			b.Group = b.ID
		}
		buyers[b.ID] = b
	}
	buyerOf := func(id string) Buyer {
		if b, ok := buyers[id]; ok {
			return b
		}
		return Buyer{ID: id, Name: id, Group: id, Sector: "Unknown"}
	}

	// Conversion: INR at par; a foreign currency at its attested rate, less
	// any INR appreciation stress. No rate: the invoice cannot be valued.
	rate := func(ccy string) (int64, bool) {
		if ccy == "INR" || ccy == "" {
			return 1_000_000, true
		}
		m, ok := in.RatesMicros[ccy]
		if !ok || m <= 0 {
			return 0, false
		}
		return m - applyBps(m, in.Stress.INRAppreciationBps), true
	}

	rcvs := append([]Receivable(nil), in.Receivables...)
	sort.Slice(rcvs, func(i, j int) bool { return rcvs[i].ID < rcvs[j].ID })

	// MSMED §15: a buyer that paid any invoice, or still owes one, more than
	// LatePayerDays after issue is a late payer.
	late := map[string]bool{}
	for _, r := range rcvs {
		end := in.AsOf
		if r.Status == "PAID" && r.PaidAt != "" {
			end = r.PaidAt
		} else if r.Status != "ACCEPTED" && r.Status != "DISPUTED" {
			continue
		}
		if d, ok := daysBetween(r.IssueDate, end); ok && d > p.LatePayerDays {
			late[r.BuyerID] = true
		}
	}

	overdue := func(r Receivable) bool {
		d, ok := daysBetween(r.DueDate, in.AsOf)
		return r.Status == "ACCEPTED" && ok && d > 0
	}
	lapsed := func(r Receivable) bool {
		d, ok := daysBetween(r.RealisationDue, in.AsOf)
		return r.RealisationDue != "" && ok && d > 0
	}
	live := func(r Receivable) bool { return r.Status == "ACCEPTED" || r.Status == "DISPUTED" }

	// Exposure by group and sector over open INR value of live invoices.
	groupOpen, sectorOpen := map[string]int64{}, map[string]int64{}
	overdueGroups := map[string]bool{}
	var totalOpen, overdueOpen int64
	openINR := map[string]int64{}
	for _, r := range rcvs {
		if !live(r) {
			continue
		}
		m, ok := rate(r.Ccy)
		if !ok {
			continue
		}
		v := inr(r.Amount, m)
		openINR[r.ID] = v
		b := buyerOf(r.BuyerID)
		groupOpen[b.Group] += v
		sectorOpen[b.Sector] += v
		totalOpen += v
		if overdue(r) {
			overdueGroups[b.Group] = true
			overdueOpen += v
		}
	}
	largestGroup, largestSector := largest(groupOpen), largest(sectorOpen)
	if in.Stress.DefaultLargestGroup && largestGroup != "" {
		overdueGroups[largestGroup] = true
	}
	res.Groups, res.Sectors = exposures(groupOpen, totalOpen), exposures(sectorOpen, totalOpen)
	for _, g := range res.Groups {
		res.HHI += g.ShareBps * g.ShareBps / 10000
	}
	res.OpenFace = totalOpen

	var haircutLoss, excludedLoss, contagionLoss, lateLoss, fxLoss, fxOffset, stressFXLoss int64
	groupLendable := map[string]int64{}
	termsOver45, unhedgedAny := false, false
	for _, r := range rcvs {
		b := buyerOf(r.BuyerID)
		ln := Line{ReceivableID: r.ID, BuyerID: r.BuyerID, Group: b.Group, Sector: b.Sector, Status: r.Status, Ccy: r.Ccy, Codes: []string{}}
		switch {
		case r.Status == "REGISTERED":
			ln.Excluded, ln.Codes = true, append(ln.Codes, "NOT_ACCEPTED")
			res.Lines = append(res.Lines, ln)
			continue
		case !live(r):
			continue
		}
		m, ok := rate(r.Ccy)
		if !ok {
			continue
		}
		ln.OpenINR = openINR[r.ID]
		ln.ExistingINR = inr(r.Financed+r.Reserved+r.Pledged, m)
		if in.Stress.INRAppreciationBps > 0 && r.Ccy != "INR" {
			ln.Codes = append(ln.Codes, "STRESS_INR_APPRECIATION")
			stressFXLoss += inr(r.Amount, in.RatesMicros[r.Ccy]) - ln.OpenINR
		}
		if d, ok := daysBetween(r.IssueDate, r.DueDate); ok && d > p.LatePayerDays {
			termsOver45 = true
			ln.Codes = append(ln.Codes, "MSMED_TERMS_OVER_45_DAYS")
		}
		stressedDefault := in.Stress.DefaultLargestGroup && b.Group == largestGroup
		exclude := func(code string) {
			ln.Excluded, ln.HaircutBps = true, 10000
			ln.Codes = append(ln.Codes, code)
			excludedLoss += ln.OpenINR
		}
		switch {
		case r.Status == "DISPUTED":
			exclude("DISPUTED_EXCLUDED")
		case r.PaymentPending:
			exclude("PAYMENT_PENDING_EXCLUDED")
		case overdue(r):
			exclude("OVERDUE_EXCLUDED")
		case lapsed(r):
			exclude("REALISATION_DEADLINE_PASSED")
		case stressedDefault:
			exclude("STRESS_BUYER_DEFAULT")
		default:
			h, ok := p.TierHaircutBps[b.Tier]
			if ok {
				ln.Codes = append(ln.Codes, "BUYER_TIER_"+b.Tier)
			} else {
				h = p.UnratedHaircutBps
				ln.Codes = append(ln.Codes, "BUYER_UNRATED")
			}
			if d, ok := daysBetween(in.AsOf, r.DueDate); ok && d > p.LongTenorDays {
				h += p.LongTenorAddBps
				ln.Codes = append(ln.Codes, "LONG_TENOR")
			}
			if in.Stress.SectorShockBps > 0 && b.Sector == largestSector {
				h += in.Stress.SectorShockBps
				ln.Codes = append(ln.Codes, "STRESS_SECTOR_SHOCK")
			}
			if r.RealisationDue != "" {
				if d, ok := daysBetween(in.AsOf, r.RealisationDue); ok && d <= p.RealisationWarnDays {
					h += p.RealisationNearBps
					ln.Codes = append(ln.Codes, "REALISATION_DEADLINE_NEAR")
				}
			}
			base := h
			if overdueGroups[b.Group] {
				h += p.OverdueContagionBps
				ln.Codes = append(ln.Codes, "BUYER_GROUP_HAS_OVERDUE")
			}
			withContagion := h
			if late[r.BuyerID] {
				h += p.LatePayerAddBps
				ln.Codes = append(ln.Codes, "MSMED_LATE_PAYER")
			}
			withLate := h
			// Foreign currency: a volatility haircut on the unhedged share of
			// the value; the hedged share keeps (1 - offset) of it.
			var fxBps int64
			if r.Ccy != "INR" && r.Amount > 0 {
				hedged := min(max(r.Hedged, 0), r.Amount)
				hedgedShare := hedged * 10000 / r.Amount
				full := applyBps(p.FXHaircutBps, 10000-hedgedShare)
				reduced := applyBps(applyBps(p.FXHaircutBps, hedgedShare), 10000-p.HedgeOffsetBps)
				fxBps = full + reduced
				if hedged < r.Amount {
					ln.Codes = append(ln.Codes, "UNHEDGED_FX_EXPOSURE")
					unhedgedAny = true
				}
				if hedged > 0 {
					ln.Codes = append(ln.Codes, "HEDGE_OFFSET")
					fxOffset += applyBps(ln.OpenINR, applyBps(p.FXHaircutBps, hedgedShare)) - applyBps(ln.OpenINR, reduced)
				}
				h += fxBps
			}
			if h < p.MinHaircutBps {
				h = p.MinHaircutBps
			}
			h = min(h, 10000)
			ln.HaircutBps = h
			lend := ln.OpenINR - applyBps(ln.OpenINR, h)
			// Attribute the loss to each layer, in order, within the cap.
			cap := func(x int64) int64 { return applyBps(ln.OpenINR, min(x, 10000)) }
			contagion := cap(withContagion) - cap(base)
			lateL := cap(withLate) - cap(withContagion)
			fxL := cap(withLate+fxBps) - cap(withLate)
			// The ledger's own available value bounds what one invoice lends.
			if availINR := inr(r.Available+r.Financed+r.Reserved+r.Pledged, m); lend > availINR {
				lend = max(availINR, 0)
				ln.Codes = append(ln.Codes, "NETWORK_AVAILABILITY_LIMIT")
			}
			ln.Lendable = lend
			contagionLoss += contagion
			lateLoss += lateL
			fxLoss += fxL
			haircutLoss += ln.OpenINR - lend - contagion - lateL - fxL
			groupLendable[b.Group] += lend
			res.Lendable += lend
		}
		res.Lines = append(res.Lines, ln)
	}

	// Concentration cap.
	var capLoss int64
	if res.Lendable > 0 {
		capAmt := applyBps(res.Lendable, p.MaxGroupShareBps)
		groups := make([]string, 0, len(groupLendable))
		for g := range groupLendable {
			groups = append(groups, g)
		}
		sort.Strings(groups)
		for _, g := range groups {
			if v := groupLendable[g]; v > capAmt {
				capLoss += v - capAmt
				res.Reasons = append(res.Reasons, Reason{Code: "CONCENTRATION_CAP", Impact: -(v - capAmt),
					Message: fmt.Sprintf("Buyer group %s would supply %s of lendable value; only %s (%s) is counted", buyerName(buyers, g), pct(v*10000/res.Lendable), pct(p.MaxGroupShareBps), FormatINR(capAmt))})
			}
		}
	}
	afterCap := res.Lendable - capLoss

	// Portfolio penalties.
	penaltyBps := int64(0)
	if res.HHI > p.HHIPenaltyThreshold {
		penaltyBps += p.HHIPenaltyBps
		res.Reasons = append(res.Reasons, Reason{Code: "HIGH_CONCENTRATION", Impact: -applyBps(afterCap, p.HHIPenaltyBps),
			Message: fmt.Sprintf("Buyer-group concentration index %d is above %d; portfolio haircut %s", res.HHI, p.HHIPenaltyThreshold, pct(p.HHIPenaltyBps))})
	}
	for _, s := range res.Sectors {
		if s.ShareBps > p.SectorShareThreshold {
			penaltyBps += p.SectorPenaltyBps
			res.Reasons = append(res.Reasons, Reason{Code: "SECTOR_CONCENTRATION", Impact: -applyBps(afterCap, p.SectorPenaltyBps),
				Message: fmt.Sprintf("Sector %s is %s of open invoices (threshold %s); portfolio haircut %s", s.Name, pct(s.ShareBps), pct(p.SectorShareThreshold), pct(p.SectorPenaltyBps))})
			break
		}
	}
	penalty := applyBps(afterCap, penaltyBps)
	afterPenalty := afterCap - penalty

	// Guarantee uplift, bounded by the haircuts it offsets.
	var uplift, cover int64
	if !in.Stress.GuarantorUnavailable {
		for _, g := range in.Guarantees {
			cover += max(g.Remaining, 0)
			if d, ok := daysBetween(in.AsOf, g.ExpiresOn); ok && d <= p.GuaranteeExpiryDays {
				res.Review = append(res.Review, Reason{Code: "GUARANTEE_EXPIRING", Message: fmt.Sprintf("Guarantee %s expires on %s", g.ID, g.ExpiresOn)})
			}
		}
		room := haircutLoss + contagionLoss + lateLoss + fxLoss + capLoss + penalty
		uplift = max(min(cover-applyBps(cover, p.GuarantorHaircutBps), room), 0)
		if uplift > 0 {
			res.Reasons = append(res.Reasons, Reason{Code: "GUARANTEE_UPLIFT", Impact: uplift,
				Message: fmt.Sprintf("%s of unallocated guarantee cover (after a %s haircut) offsets haircuts", FormatINR(cover), pct(p.GuarantorHaircutBps))})
		}
	} else if len(in.Guarantees) > 0 {
		res.Reasons = append(res.Reasons, Reason{Code: "STRESS_GUARANTOR_UNAVAILABLE", Message: "Stress: guarantee cover is ignored"})
	}

	var financed, pledged int64
	for _, r := range rcvs {
		if !live(r) {
			continue
		}
		if m, ok := rate(r.Ccy); ok {
			financed += inr(r.Financed+r.Reserved, m)
			pledged += inr(r.Pledged, m)
		}
	}
	res.ExistingUse = financed + pledged
	raw := afterPenalty + uplift - res.ExistingUse
	model := max(raw, 0)
	res.ModelCapacity = model
	for _, r := range rcvs {
		b := buyerOf(r.BuyerID)
		if r.Status != "ACCEPTED" || r.PaymentPending || overdue(r) || lapsed(r) || (in.Stress.DefaultLargestGroup && b.Group == largestGroup) {
			continue
		}
		if m, ok := rate(r.Ccy); ok {
			res.LedgerAvailable += inr(r.Available, m)
		}
	}
	res.Estimate = min(model, res.LedgerAvailable)

	add := func(code string, impact int64, format string, args ...any) {
		res.Reasons = append(res.Reasons, Reason{Code: code, Impact: impact, Message: fmt.Sprintf(format, args...)})
	}
	if excludedLoss > 0 {
		add("OVERDUE_OR_DISPUTED_EXCLUDED", -excludedLoss, "%s of overdue, disputed, payment-pending, lapsed or stress-defaulted invoices counts for nothing", FormatINR(excludedLoss))
	}
	if contagionLoss > 0 {
		add("BUYER_GROUP_HAS_OVERDUE", -contagionLoss, "Other invoices of a buyer group with an overdue invoice carry an extra %s haircut", pct(p.OverdueContagionBps))
	}
	if lateLoss > 0 {
		add("MSMED_LATE_PAYER", -lateLoss, "Invoices to buyers that pay micro and small suppliers beyond %d days carry an extra %s haircut", p.LatePayerDays, pct(p.LatePayerAddBps))
	}
	if termsOver45 {
		add("MSMED_TERMS_OVER_45_DAYS", 0, "Some invoices carry credit periods over 45 days")
	}
	if fxLoss > 0 && !unhedgedAny {
		add("HEDGED_FX_RESIDUAL", -fxLoss, "Fully hedged foreign-currency value keeps %s of the volatility haircut", pct(10000-p.HedgeOffsetBps))
	} else if fxLoss > 0 {
		add("UNHEDGED_FX_EXPOSURE", -fxLoss, "Foreign-currency value carries a %s volatility haircut on its unhedged part", pct(p.FXHaircutBps))
	}
	if fxOffset > 0 {
		add("HEDGE_OFFSET", fxOffset, "Hedges booked on the network give back %s of the volatility haircut on the hedged part", pct(p.HedgeOffsetBps))
	}
	if stressFXLoss > 0 {
		add("STRESS_INR_APPRECIATION", -stressFXLoss, "Stress: INR %s stronger takes %s off foreign-currency invoices", pct(in.Stress.INRAppreciationBps), FormatINR(stressFXLoss))
	}
	if financed > 0 {
		add("EXISTING_FINANCING", -financed, "%s is already financed or reserved on the shared ledger", FormatINR(financed))
	}
	if pledged > 0 {
		add("PLEDGED_VALUE", -pledged, "%s is already hypothecated as security on the shared ledger", FormatINR(pledged))
	}
	if res.Estimate < model {
		add("LEDGER_AVAILABILITY_CAP", res.Estimate-model, "Current invoices have only %s unclaimed on the ledger; the estimate cannot exceed it", FormatINR(res.LedgerAvailable))
	}
	sort.SliceStable(res.Reasons, func(i, j int) bool { return abs(res.Reasons[i].Impact) > abs(res.Reasons[j].Impact) })

	// Human review.
	if totalOpen > 0 && overdueOpen*10000/totalOpen > p.ReviewOverdueShare {
		res.Review = append(res.Review, Reason{Code: "HIGH_OVERDUE_SHARE", Message: fmt.Sprintf("%s of open invoices are overdue", pct(overdueOpen*10000/totalOpen))})
	}
	for _, g := range res.Groups {
		if g.ShareBps > p.ReviewGroupShare {
			res.Review = append(res.Review, Reason{Code: "SINGLE_GROUP_DEPENDENCE", Message: fmt.Sprintf("Buyer group %s is %s of open invoices", buyerName(buyers, g.Name), pct(g.ShareBps))})
		}
	}
	lateIDs := make([]string, 0, len(late))
	for id := range late {
		lateIDs = append(lateIDs, id)
	}
	sort.Strings(lateIDs)
	for _, id := range lateIDs {
		res.Review = append(res.Review, Reason{Code: "BUYER_PAYS_LATE", Message: fmt.Sprintf("%s pays MSME invoices beyond %d days", buyerOf(id).Name, p.LatePayerDays)})
	}
	for _, r := range rcvs {
		if r.Status == "DISPUTED" {
			res.Review = append(res.Review, Reason{Code: "OPEN_DISPUTE", Message: "Invoice " + r.ID + " is disputed"})
		}
		if r.PaymentPending && live(r) {
			res.Review = append(res.Review, Reason{Code: "UNCONFIRMED_PAYMENT", Message: "Invoice " + r.ID + " has a reported payment awaiting confirmation"})
		}
		if r.RealisationDue != "" && live(r) {
			if d, ok := daysBetween(in.AsOf, r.RealisationDue); ok && d >= 0 && d <= p.RealisationWarnDays {
				res.Review = append(res.Review, Reason{Code: "REALISATION_DEADLINE_NEAR", Message: fmt.Sprintf("Invoice %s must be realised by %s", r.ID, r.RealisationDue)})
			}
		}
	}

	res.Waterfall = []Step{
		{Label: "Open value of accepted invoices (INR)", Amount: totalOpen, Total: true},
		{Label: "Overdue, disputed, pending or lapsed", Amount: -excludedLoss, Code: "OVERDUE_OR_DISPUTED_EXCLUDED"},
		{Label: "Buyer-tier, tenor and availability haircuts", Amount: -haircutLoss},
		{Label: "Overdue contagion within buyer group", Amount: -contagionLoss, Code: "BUYER_GROUP_HAS_OVERDUE"},
		{Label: "Late-paying buyers (MSMED 45 days)", Amount: -lateLoss, Code: "MSMED_LATE_PAYER"},
		{Label: "Foreign-currency volatility, after hedges", Amount: -fxLoss, Code: "UNHEDGED_FX_EXPOSURE"},
		{Label: "Lendable value", Amount: res.Lendable, Total: true},
		{Label: "Single buyer-group cap", Amount: -capLoss, Code: "CONCENTRATION_CAP"},
		{Label: "Portfolio concentration penalties", Amount: -penalty},
		{Label: "Guarantee uplift", Amount: uplift, Code: "GUARANTEE_UPLIFT"},
		{Label: "Already financed or reserved (ledger)", Amount: -financed, Code: "EXISTING_FINANCING"},
		{Label: "Already hypothecated (ledger)", Amount: -pledged, Code: "PLEDGED_VALUE"},
		{Label: "Floor at zero", Amount: model - raw},
		{Label: "Model capacity", Amount: model, Total: true},
		{Label: "Limited to what the ledger would accept", Amount: res.Estimate - model, Code: "LEDGER_AVAILABILITY_CAP"},
		{Label: "Indicative capacity estimate", Amount: res.Estimate, Total: true},
	}
	switch {
	case res.Estimate == 0:
		res.Status = "NO_CAPACITY"
	case len(res.Review) > 0:
		res.Status = "REVIEW_REQUIRED"
	default:
		res.Status = "INDICATIVE"
	}
	res.InputsHash = hashJSON(in)
	res.ResultHash = hashJSON(struct {
		V       string
		I       string
		E, M, L int64
		R       []Reason
		W       []Step
	}{res.ModelVersion, res.InputsHash, res.Estimate, res.ModelCapacity, res.Lendable, res.Reasons, res.Waterfall})
	return res
}

func buyerName(buyers map[string]Buyer, group string) string {
	for _, b := range buyers {
		if b.Group == group && b.ID == group {
			return b.Name
		}
	}
	return group
}

func largest(m map[string]int64) string {
	best, bv := "", int64(-1)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if m[k] > bv {
			best, bv = k, m[k]
		}
	}
	return best
}

func exposures(m map[string]int64, total int64) []Exposure {
	out := make([]Exposure, 0, len(m))
	for k, v := range m {
		e := Exposure{Name: k, Open: v}
		if total > 0 {
			e.ShareBps = v * 10000 / total
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Open != out[j].Open {
			return out[i].Open > out[j].Open
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func hashJSON(v any) string {
	b, _ := json.Marshal(v)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// FormatINR formats paise as rupees with Indian digit grouping.
func FormatINR(p int64) string {
	neg := p < 0
	if neg {
		p = -p
	}
	s := fmt.Sprint(p / 100)
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		out := ""
		for len(head) > 2 {
			out = "," + head[len(head)-2:] + out
			head = head[:len(head)-2]
		}
		s = head + out + "," + tail
	}
	if neg {
		return "-₹" + s
	}
	return "₹" + s
}
