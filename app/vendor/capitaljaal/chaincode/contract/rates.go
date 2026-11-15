package contract

import (
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Reference exchange rates (D7, L5).
//
// The Network organisation's rate publisher attests one reference rate per
// currency pair, "<CCY>/INR". Chaincode reads it by key, never from the
// internet, so every endorser values a foreign amount the same way. Rates
// are for valuation and records only: Capital Jaal never quotes, deals or
// books FX. Attestation boundary (T5): the network trusts the publisher's
// signature, as it trusts a bank's on its own claims.

func init() {
	write("PublishRate", publishRate)
	query("ReadRate", readRate)
}

// maxRateMicros bounds a rate at 1,000,000 INR per unit: anything above is
// a typo, not a currency.
const maxRateMicros = 1_000_000 * 1_000_000

type PublishRateReq struct {
	WSReq
	Ccy        string `json:"ccy"`
	RateMicros int64  `json:"rateMicros"`
	AsOf       string `json:"asOf"`
}

func publishRate(c *Ctx, r PublishRateReq) (any, error) {
	if err := c.requireRole(model.RoleRatePublisher); err != nil {
		return nil, err
	}
	if !model.KnownCurrency(r.Ccy) {
		return nil, codes.New(codes.UnsupportedCurrency, "%q", r.Ccy)
	}
	if r.Ccy == model.INR {
		return nil, codes.New(codes.BadRequest, "rates are quoted against INR; INR needs none")
	}
	if r.RateMicros <= 0 || r.RateMicros > maxRateMicros {
		return nil, codes.New(codes.InvalidAmount, "rateMicros %d", r.RateMicros)
	}
	asOf, err := model.ParseStamp("asOf", r.AsOf)
	if err != nil {
		return nil, err
	}
	if asOf.After(c.Now) {
		return nil, codes.New(codes.BadRequest, "asOf is in the future")
	}

	pair := model.RatePair(r.Ccy)
	key := model.RateFixKey(c.WS, pair)
	var fx model.RateFix
	found, err := c.get(key, &fx)
	if err != nil {
		return nil, err
	}
	if found && !model.Before(fx.AsOf, model.Stamp(asOf)) {
		return nil, codes.New(codes.BadRequest, "a rate as of %s is already attested; publish a newer one", fx.AsOf)
	}
	fx.Pair, fx.RateMicros, fx.AsOf, fx.Source = pair, r.RateMicros, model.Stamp(asOf), "NETWORK-REF"
	c.Say("%s attested %s at %d micros as of %s", c.Actor.ID, pair, r.RateMicros, fx.AsOf)
	if found {
		return fx, c.update(key, &fx)
	}
	return fx, c.create(key, model.DocRateFix, pair, &fx)
}

// rate returns the attested rate for ccy, refusing one older than the
// workspace allows.
func (c *Ctx) rate(ccy string) (*model.RateFix, error) {
	var fx model.RateFix
	found, err := c.get(model.RateFixKey(c.WS, model.RatePair(ccy)), &fx)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, codes.New(codes.RateNotAttested, "%s", model.RatePair(ccy))
	}
	cfg, _, err := c.loadConfig()
	if err != nil {
		return nil, err
	}
	asOf, err := model.ParseStamp("asOf", fx.AsOf)
	if err != nil {
		return nil, codes.New(codes.Internal, "stored rate: %v", err)
	}
	if c.Now.Sub(asOf) > time.Duration(cfg.RateMaxAgeSeconds)*time.Second {
		return nil, codes.New(codes.RateStale, "%s as of %s; at most %ds old", fx.Pair, fx.AsOf, cfg.RateMaxAgeSeconds)
	}
	return &fx, nil
}

type RateReq struct {
	WSReq
	Ccy string `json:"ccy"`
}

// readRate is open to every participant: reference rates are public.
func readRate(c *Ctx, r RateReq) (any, error) {
	if !model.KnownCurrency(r.Ccy) || r.Ccy == model.INR {
		return nil, codes.New(codes.UnsupportedCurrency, "%q", r.Ccy)
	}
	var fx model.RateFix
	found, err := c.get(model.RateFixKey(c.WS, model.RatePair(r.Ccy)), &fx)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, codes.New(codes.RateNotAttested, "%s", model.RatePair(r.Ccy))
	}
	return fx, nil
}
