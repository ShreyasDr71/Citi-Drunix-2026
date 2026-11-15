package model

import (
	"math/big"

	"capitaljaal/chaincode/codes"
)

// ISO 4217 codes the network knows. A foreign currency is usable only once
// a reference rate for it has been attested.
const (
	INR = "INR"
	USD = "USD"
	EUR = "EUR"
)

// minorDigits is each known currency's minor-unit exponent.
var minorDigits = map[string]int{INR: 2, USD: 2, EUR: 2}

// KnownCurrency reports whether ccy is an ISO code the network handles.
func KnownCurrency(ccy string) bool { _, ok := minorDigits[ccy]; return ok }

// Amt is an amount in integer minor units (paise, cents) with its ISO 4217
// currency, shaped like ISO 20022's ActiveCurrencyAndAmount.
type Amt struct {
	Ccy   string `json:"ccy"`
	Value int64  `json:"value"`
}

// Validate checks the currency is known and the value is positive.
func (a Amt) Validate() error {
	if !KnownCurrency(a.Ccy) {
		return codes.New(codes.UnsupportedCurrency, "%q", a.Ccy)
	}
	if a.Value <= 0 {
		return codes.New(codes.InvalidAmount, "%d", a.Value)
	}
	return nil
}

// RatePair is the RateFix pair for converting ccy to INR.
func RatePair(ccy string) string { return ccy + "/" + INR }

// rateScale is RateFix.RateMicros' fixed-point scale.
const rateScale = 1_000_000

// ToINR converts minor units of a foreign currency to paise at rateMicros
// (INR per unit x 1e6), rounding down. Both currencies here use 2 minor
// digits, so minor units convert directly. Uses big integers so large
// invoices cannot overflow, and rounds the same way on every endorser.
func ToINR(minor, rateMicros int64) (int64, error) {
	if minor < 0 || rateMicros <= 0 {
		return 0, codes.New(codes.InvalidAmount, "convert %d at %d", minor, rateMicros)
	}
	v := new(big.Int).Mul(big.NewInt(minor), big.NewInt(rateMicros))
	v.Quo(v, big.NewInt(rateScale))
	if !v.IsInt64() {
		return 0, codes.New(codes.InvalidAmount, "conversion overflows")
	}
	return v.Int64(), nil
}
