// Package cast is the demo's simulated participants: every one fictional,
// each signing with its own org's client identity (D11, L13).
//
// Names, GSTINs and LEIs never go on the ledger; they live off-ledger and
// the ledger carries a keyed fingerprint (L6). The identifiers here are
// built so they cannot be valid: each carries a "TEST" marker and a check
// character no real GSTIN or LEI algorithm would produce.
package cast

import (
	"sort"

	"capitaljaal/app/internal/fabric"
	"capitaljaal/chaincode/model"
)

// Member is one simulated participant.
type Member struct {
	ID     string        `json:"id"` // participant ID on the ledger
	Name   string        `json:"name"`
	Short  string        `json:"short"`
	Role   model.Role    `json:"role"`
	MSP    string        `json:"msp"`
	Org    string        `json:"org"` // display name of the organisation
	Signer fabric.Signer `json:"-"`
	// Admin members bootstrap their org in each workspace.
	Admin bool `json:"admin"`
	// RegisteredBy is the admin who registers a non-admin member.
	RegisteredBy string `json:"registeredBy,omitempty"`
	// Identifiers (off-ledger only).
	GSTIN  string `json:"gstin,omitempty"`
	LEI    string `json:"lei,omitempty"`
	City   string `json:"city,omitempty"`
	Sector string `json:"sector,omitempty"`
	Blurb  string `json:"blurb"`
}

func user(msp, org string, n int) fabric.Signer {
	return fabric.Signer{MSP: msp, User: "User" + string(rune('0'+n)) + "@" + org + ".jaal.test"}
}

// All is the cast, in bootstrap order: admins first.
var All = []Member{
	{ID: "ops", Name: "Network Operations", Short: "Operations", Role: model.RoleOperator, MSP: "NetworkMSP", Org: "Network",
		Signer: user("NetworkMSP", "network", 1), Admin: true, Blurb: "Runs the network: reservation lifetime, limits, rate age."},
	{ID: "msme", Name: "Kavach Auto Components Pvt Ltd", Short: "Kavach Auto", Role: model.RoleSupplier, MSP: "TradeMSP", Org: "Trade",
		Signer: user("TradeMSP", "trade", 1), Admin: true, GSTIN: "27TESTK0001A1Z!", City: "Pune", Sector: "Auto components",
		Blurb: "MSME. Makes brake assemblies for Indian vehicle makers; sells on 60-90 day terms."},
	{ID: "bankA", Name: "BankA", Short: "BankA", Role: model.RoleLender, MSP: "BankAMSP", Org: "BankA",
		Signer: user("BankAMSP", "banka", 1), Admin: true, LEI: "TEST00BANKA00000000!", Blurb: "Lender and authorised dealer: invoice finance, hedges, credit lines."},
	{ID: "bankB", Name: "BankB", Short: "BankB", Role: model.RoleLender, MSP: "BankBMSP", Org: "BankB",
		Signer: user("BankBMSP", "bankb", 1), Admin: true, LEI: "TEST00BANKB00000000!", Blurb: "Lender and factoring company."},

	{ID: "buyer", Name: "Sahyadri Vehicle Works Ltd", Short: "Sahyadri Vehicles", Role: model.RoleBuyer, MSP: "TradeMSP", Org: "Trade",
		Signer: user("TradeMSP", "trade", 2), RegisteredBy: "msme", GSTIN: "27TESTS0002B1Z!", City: "Chakan", Sector: "Automotive",
		Blurb: "Large Indian buyer. Accepts invoices and pays on time."},
	{ID: "buyer2", Name: "Godavari Tractors Ltd", Short: "Godavari Tractors", Role: model.RoleBuyer, MSP: "TradeMSP", Org: "Trade",
		Signer: user("TradeMSP", "trade", 4), RegisteredBy: "msme", GSTIN: "36TESTG0004D1Z!", City: "Hyderabad", Sector: "Farm equipment",
		Blurb: "Indian buyer that pays its MSME suppliers late."},
	{ID: "exporter", Name: "Noyyal Knitwear Exports", Short: "Noyyal Knitwear", Role: model.RoleSupplier, MSP: "TradeMSP", Org: "Trade",
		Signer: user("TradeMSP", "trade", 3), RegisteredBy: "msme", GSTIN: "33TESTN0003C1Z!", City: "Tiruppur", Sector: "Textiles",
		Blurb: "MSME exporter. Invoices overseas buyers in US dollars."},
	{ID: "usbuyer", Name: "Harborline Apparel Inc.", Short: "Harborline Apparel", Role: model.RoleBuyer, MSP: "TradeMSP", Org: "Trade",
		Signer: user("TradeMSP", "trade", 5), RegisteredBy: "msme", City: "Overseas", Sector: "Apparel retail",
		Blurb: "Overseas buyer, represented on the Trade node for the demo."},
	{ID: "guarantor", Name: "Sahyog Credit Guarantee Fund", Short: "Sahyog Fund", Role: model.RoleGuarantor, MSP: "NetworkMSP", Org: "Network",
		Signer: user("NetworkMSP", "network", 2), RegisteredBy: "ops", Blurb: "Issues partial guarantees on MSME lending."},
	{ID: "rates", Name: "Reference Rate Desk", Short: "Rate desk", Role: model.RoleRatePublisher, MSP: "NetworkMSP", Org: "Network",
		Signer: user("NetworkMSP", "network", 3), RegisteredBy: "ops", Blurb: "Attests reference exchange rates for valuation."},
}

var byID = func() map[string]Member {
	m := map[string]Member{}
	for _, x := range All {
		m[x.ID] = x
	}
	return m
}()

// Get returns a member by participant ID.
func Get(id string) (Member, bool) { m, ok := byID[id]; return m, ok }

// Orgs is every organisation, in a fixed order.
var Orgs = []string{"BankAMSP", "BankBMSP", "TradeMSP", "NetworkMSP"}

// OrgName is an org's display name.
func OrgName(msp string) string {
	switch msp {
	case "BankAMSP":
		return "BankA"
	case "BankBMSP":
		return "BankB"
	case "TradeMSP":
		return "Trade"
	case "NetworkMSP":
		return "Network"
	}
	return msp
}

// Names maps every participant ID to its display name, for the UI. Lenders
// see each other only as "another lender" where need-to-know applies; that
// is the views package's job, not this map's.
func Names() map[string]string {
	out := map[string]string{}
	for _, m := range All {
		out[m.ID] = m.Short
	}
	return out
}

// IDs lists every participant ID, sorted.
func IDs() []string {
	out := make([]string, 0, len(All))
	for _, m := range All {
		out = append(out, m.ID)
	}
	sort.Strings(out)
	return out
}
