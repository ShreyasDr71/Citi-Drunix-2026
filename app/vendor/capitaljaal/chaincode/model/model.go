// Package model is Capital Jaal's ledger data model.
//
// One idea underneath every claim type: an underlying value (an invoice's
// eligible value, its foreign-currency exposure, or a guarantee's cover) is a
// rules.Bucket, and every claim draws on exactly one bucket. Financing and
// pledges share the invoice's eligible value; hedges draw on the separate
// foreign-currency exposure, because an export invoice may legitimately be
// both financed and hedged; guarantee cover draws on the guarantee.
//
// What goes on the shared ledger is deliberately thin: pseudonymous
// participant IDs, keyed fingerprints instead of GSTINs or invoice numbers,
// and SHA-256 digests instead of documents or loan terms. Personal data stays
// off-ledger, where it can be deleted.
//
// Every record carries:
//   - Doc: its type, so the API's SQL read model can select by type;
//   - WS: the demo workspace it belongs to;
//   - Version: bumped on every write, checked against expectedVersion.
package model

import (
	"slices"
	"time"

	"capitaljaal/chaincode/rules"
)

// Doc types, stored in every record's "doc" field.
const (
	DocOrgAdmin    = "orgAdmin"
	DocParticipant = "participant"
	DocIdentity    = "identity"
	DocConfig      = "config"
	DocReceivable  = "receivable"
	DocInvoiceFP   = "invoiceFingerprint"
	DocConsent     = "consent"
	DocClaim       = "claim"
	DocGuarantee   = "guarantee"
	DocEvidence    = "paymentEvidence"
	DocPaymentRef  = "paymentRef"
	DocRateFix     = "rateFix"
	DocAudit       = "audit"
)

// Base is embedded in every record.
type Base struct {
	Doc     string `json:"doc"`
	WS      string `json:"ws"`
	ID      string `json:"id"`
	Version int64  `json:"version"`
	// CreatedAt / UpdatedAt are RFC 3339 transaction timestamps (UTC).
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	// UpdatedTx is the ID of the transaction that last wrote the record.
	UpdatedTx string `json:"updatedTx"`
}

// B returns the record's Base; every record type gets it by embedding.
func (b *Base) B() *Base { return b }

// ---------------------------------------------------------------------------
// Participants and identities (T3)

// Role is what a participant may do.
type Role string

const (
	RoleSupplier      Role = "SUPPLIER"       // the MSME selling goods
	RoleBuyer         Role = "BUYER"          // the invoice's debtor
	RoleLender        Role = "LENDER"         // bank or factoring company
	RoleGuarantor     Role = "GUARANTOR"      // issues guarantee cover
	RoleRatePublisher Role = "RATE_PUBLISHER" // attests reference exchange rates
	RoleOperator      Role = "OPERATOR"       // network operations (config)
)

// Roles is every role, for validation.
var Roles = []Role{RoleSupplier, RoleBuyer, RoleLender, RoleGuarantor, RoleRatePublisher, RoleOperator}

// RoleOrgs is which organisations may hold each role. It stops one org from
// registering participants that act for another stakeholder group: a bank
// cannot register its own "buyer" to accept invoices it then finances.
var RoleOrgs = map[Role][]string{
	RoleSupplier:      {"TradeMSP"},
	RoleBuyer:         {"TradeMSP"},
	RoleLender:        {"BankAMSP", "BankBMSP"},
	RoleGuarantor:     {"NetworkMSP"},
	RoleRatePublisher: {"NetworkMSP"},
	RoleOperator:      {"NetworkMSP"},
}

// RoleAllowedIn reports whether an org may hold role.
func RoleAllowedIn(role Role, mspID string) bool { return slices.Contains(RoleOrgs[role], mspID) }

// OrgAdmin records the first administrator of an organisation in a
// workspace. Its ID is the MSP ID.
type OrgAdmin struct {
	Base
	MSPID         string `json:"mspId"`
	ParticipantID string `json:"participantId"`
}

// Participant is a pseudonymous member of the network.
type Participant struct {
	Base
	MSPID string `json:"mspId"`
	Role  Role   `json:"role"`
	// Admin participants may register others in their own organisation.
	Admin bool `json:"admin"`
	// NameRef is a keyed fingerprint of the legal name and identifiers
	// (GSTIN / LEI), resolvable only in the off-ledger store.
	NameRef string `json:"nameRef"`
}

// IdentityLink maps a certificate (ledger.Identity.Key) to a participant.
type IdentityLink struct {
	Base
	IdentityKey   string `json:"identityKey"`
	ParticipantID string `json:"participantId"`
}

// Config is set by network operations.
type Config struct {
	Base
	ReservationTTLSeconds int64 `json:"reservationTtlSeconds"`
	MaxOpenReservations   int   `json:"maxOpenReservations"`
	// RateMaxAgeSeconds: a reference rate older than this is RATE_STALE.
	RateMaxAgeSeconds int64 `json:"rateMaxAgeSeconds"`
}

// DefaultConfig is used until operations sets one.
func DefaultConfig(ws string) Config {
	return Config{
		Base:                  Base{Doc: DocConfig, WS: ws, ID: "config"},
		ReservationTTLSeconds: 15 * 60,
		MaxOpenReservations:   5,
		RateMaxAgeSeconds:     24 * 60 * 60,
	}
}

// ---------------------------------------------------------------------------
// Receivables (the main underlying)

// ReceivableStatus is an invoice's lifecycle state.
type ReceivableStatus string

const (
	RcvRegistered ReceivableStatus = "REGISTERED" // supplier registered it; buyer has not accepted
	RcvAccepted   ReceivableStatus = "ACCEPTED"   // buyer accepted; claims may be made
	RcvDisputed   ReceivableStatus = "DISPUTED"   // buyer disputes; new claims frozen
	RcvCancelled  ReceivableStatus = "CANCELLED"  // withdrawn before any claim
	RcvPaid       ReceivableStatus = "PAID"       // payment evidence confirmed; claims released
)

// Receivable is one invoice from an MSME supplier to a buyer.
type Receivable struct {
	Base
	// Fingerprint is a keyed hash of the IRN-style invoice identity
	// (supplier GSTIN, invoice number, financial year), computed off-ledger.
	Fingerprint string           `json:"fingerprint"`
	Supplier    string           `json:"supplier"` // participant ID
	Buyer       string           `json:"buyer"`    // participant ID
	Amt         Amt              `json:"amt"`
	IssueDate   string           `json:"issueDate"` // YYYY-MM-DD
	DueDate     string           `json:"dueDate"`   // YYYY-MM-DD
	Status      ReceivableStatus `json:"status"`
	AcceptedAt  string           `json:"acceptedAt,omitempty"`
	PaidAt      string           `json:"paidAt,omitempty"`
	// DocDigest is the SHA-256 of the invoice document held off-ledger (B14).
	DocDigest string `json:"docDigest"`

	// Eligible is the value financing and pledges draw on, in Amt.Ccy.
	Eligible rules.Bucket `json:"eligible"`
	// FXExposure exists only for a foreign-currency invoice: hedges draw on it.
	// A domestic INR invoice never has one.
	FXExposure *rules.Bucket `json:"fxExposure,omitempty"`
	// ExportDate starts the realisation deadline (foreign-currency only).
	ExportDate string `json:"exportDate,omitempty"`
	// RealisationDue is the date export proceeds must be realised by
	// (ExportDate + RealisationMonths), YYYY-MM-DD (L5).
	RealisationDue string `json:"realisationDue,omitempty"`

	// OpenReservations counts RESERVED claims, capped by Config (B9).
	OpenReservations int `json:"openReservations"`
	// OpenClaims lists the IDs of open claims drawing on this invoice's own
	// buckets (not guarantee cover, which is reached through the financing
	// claim). Chaincode does point reads only (E6), so this index is how
	// confirmed payment evidence finds every claim to release in one
	// transaction (B7). IDs are opaque; claim details stay need-to-know.
	OpenClaims []string `json:"openClaims,omitempty"`
	// PendingEvidence is the ID of unconfirmed payment evidence, if any.
	PendingEvidence string `json:"pendingEvidence,omitempty"`
}

// IsForeign reports whether the invoice is in a currency other than INR.
func (r Receivable) IsForeign() bool { return r.Amt.Ccy != INR }

// RealisationMonths is how long after export the proceeds of a
// foreign-currency invoice must be realised (L5, FEMA; illustrative, to be
// verified). Export invoices in INR, which have a 12-month period, are out
// of scope: an INR invoice here is domestic.
const RealisationMonths = 9

// RealisationDueDate is exportDate + RealisationMonths, clamped to the end
// of the month (31 May + 9 months is 29 Feb, not 2 Mar).
func RealisationDueDate(exportDate time.Time) string {
	first := time.Date(exportDate.Year(), exportDate.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, RealisationMonths, 0)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(exportDate.Day(), last)-1).Format(time.DateOnly)
}

// InvoiceFingerprint reserves a fingerprint so an invoice is registered
// once (B10). Its ID is the fingerprint itself.
type InvoiceFingerprint struct {
	Base
	ReceivableID string `json:"receivableId"`
}

// ---------------------------------------------------------------------------
// Consent (B4, L1, L6)

// Consent is the supplier's purpose-bound permission for one lender to
// claim against one invoice. It names the purposes, expires, and can be
// withdrawn; withdrawal stops new claims but never undoes existing ones.
type Consent struct {
	Base
	ReceivableID string      `json:"receivableId"`
	Lender       string      `json:"lender"` // participant ID
	Purposes     []ClaimType `json:"purposes"`
	ExpiresAt    string      `json:"expiresAt"` // RFC 3339
	WithdrawnAt  string      `json:"withdrawnAt,omitempty"`
}

// Allows reports whether the consent permits purpose at time now (RFC 3339).
func (c Consent) Allows(purpose ClaimType, now string) bool {
	if c.WithdrawnAt != "" || !Before(now, c.ExpiresAt) {
		return false
	}
	for _, p := range c.Purposes {
		if p == purpose {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Claims (one model, typed buckets: D2)

// ClaimType is what kind of claim it is.
type ClaimType string

const (
	ClaimFinancing ClaimType = "FINANCING" // invoice financing or factoring
	ClaimPledge    ClaimType = "PLEDGE"    // collateral pledge for a credit line
	ClaimHedge     ClaimType = "HEDGE"     // FX forward against the exposure
	ClaimCover     ClaimType = "COVER"     // guarantee cover backing a financing claim
)

// BucketKind names the bucket a claim draws on.
type BucketKind string

const (
	BucketEligible   BucketKind = "ELIGIBLE"    // Receivable.Eligible
	BucketFXExposure BucketKind = "FX_EXPOSURE" // Receivable.FXExposure
	BucketCover      BucketKind = "COVER"       // Guarantee.Cover
)

// Bucket returns the bucket a claim type draws on.
func (t ClaimType) Bucket() (BucketKind, bool) {
	switch t {
	case ClaimFinancing, ClaimPledge:
		return BucketEligible, true
	case ClaimHedge:
		return BucketFXExposure, true
	case ClaimCover:
		return BucketCover, true
	}
	return "", false
}

// ClaimStatus is a claim's lifecycle state.
type ClaimStatus string

const (
	ClaimReserved  ClaimStatus = "RESERVED"  // held for a lender while it decides; expires
	ClaimActive    ClaimStatus = "ACTIVE"    // committed: funded, pledged, booked or covering
	ClaimSettled   ClaimStatus = "SETTLED"   // closed by confirmed payment evidence
	ClaimReleased  ClaimStatus = "RELEASED"  // released by its holder without payment
	ClaimExpired   ClaimStatus = "EXPIRED"   // reservation lapsed
	ClaimCancelled ClaimStatus = "CANCELLED" // withdrawn before becoming active
)

// Open reports whether the claim still holds value in its bucket.
func (s ClaimStatus) Open() bool { return s == ClaimReserved || s == ClaimActive }

// Claim is a typed claim against one bucket.
type Claim struct {
	Base
	Type ClaimType `json:"type"`
	// UnderlyingID is the receivable (FINANCING, PLEDGE, HEDGE) or the
	// guarantee (COVER).
	UnderlyingID string     `json:"underlyingId"`
	Bucket       BucketKind `json:"bucket"`
	// ReceivableID is the invoice the claim ultimately concerns; for COVER it
	// is the invoice of the financing claim it backs.
	ReceivableID string `json:"receivableId"`
	Holder       string `json:"holder"`    // participant ID
	HolderMSP    string `json:"holderMsp"` // org that controls the claim
	// Amt is the original claimed amount; Outstanding is what it still draws.
	Amt         Amt         `json:"amt"`
	Outstanding int64       `json:"outstanding"`
	Status      ClaimStatus `json:"status"`
	// ExpiresAt is set while RESERVED (RFC 3339).
	ExpiresAt string `json:"expiresAt,omitempty"`
	// TermsHash is the SHA-256 of the canonical private terms (rate, tenor),
	// stored in the holder bank's private collection (B13).
	TermsHash string `json:"termsHash,omitempty"`
	// CoverClaimID links a FINANCING claim to its COVER claim (one at most).
	CoverClaimID string `json:"coverClaimId,omitempty"`
	// CoversClaimID links a COVER claim back to the FINANCING claim.
	CoversClaimID string `json:"coversClaimId,omitempty"`
	// ReductionReason records why Outstanding was last reduced or the claim
	// released (B8). It is a fixed code, never free text, so nothing personal
	// lands on the shared ledger.
	ReductionReason ReductionReason `json:"reductionReason,omitempty"`
	// ExternalRef is optional evidence of the claim outside the network,
	// e.g. a CERSAI filing or TReDS factoring-unit reference (digest only).
	ExternalRef string `json:"externalRef,omitempty"`
	// EvidenceID is the confirmed payment evidence that closed the claim.
	EvidenceID string `json:"evidenceId,omitempty"`
	// RefRateMicros and RefRateAsOf record, for a HEDGE, the attested
	// reference rate it was valued at when booked. The dealt forward rate is
	// private terms, never here.
	RefRateMicros int64  `json:"refRateMicros,omitempty"`
	RefRateAsOf   string `json:"refRateAsOf,omitempty"`
}

// ReductionReason is why a holder reduced or released a claim.
type ReductionReason string

const (
	ReasonRepaidOffNetwork ReductionReason = "REPAID_OFF_NETWORK" // paid outside any rail we record
	ReasonPartialRepayment ReductionReason = "PARTIAL_REPAYMENT"
	ReasonCreditNote       ReductionReason = "CREDIT_NOTE" // invoice value reduced by the supplier
	ReasonWriteOff         ReductionReason = "WRITE_OFF"
	ReasonCorrection       ReductionReason = "CORRECTION"
	ReasonFacilityClosed   ReductionReason = "FACILITY_CLOSED"
)

// ReductionReasons is every reason, for validation.
var ReductionReasons = []ReductionReason{ReasonRepaidOffNetwork, ReasonPartialRepayment, ReasonCreditNote, ReasonWriteOff, ReasonCorrection, ReasonFacilityClosed}

// ---------------------------------------------------------------------------
// Guarantees (B5)

// GuaranteeStatus is a guarantee's lifecycle state.
type GuaranteeStatus string

const (
	GuaranteeActive    GuaranteeStatus = "ACTIVE"
	GuaranteeWithdrawn GuaranteeStatus = "WITHDRAWN"
)

// Guarantee is cover issued by a guarantor for one MSME, payable to one
// beneficiary lender. Its Cover bucket is drawn by COVER claims.
type Guarantee struct {
	Base
	Guarantor   string       `json:"guarantor"`   // participant ID
	MSME        string       `json:"msme"`        // supplier participant ID
	Beneficiary string       `json:"beneficiary"` // lender participant ID
	Ccy         string       `json:"ccy"`
	Cover       rules.Bucket `json:"cover"`
	// MaxRatioBps caps cover per financing claim, in basis points of the
	// claim (e.g. 7500 = 75%).
	MaxRatioBps  int64           `json:"maxRatioBps"`
	ExpiresAt    string          `json:"expiresAt"`
	Transferable bool            `json:"transferable"`
	Status       GuaranteeStatus `json:"status"`
}

// ---------------------------------------------------------------------------
// Payment evidence (B6, B7, L2)
//
// Capital Jaal never moves money. It records signed evidence that a payment
// happened on some other rail, and releases ledger claims when the payee
// confirms it.

// EvidenceSource is the rail the payment evidence comes from (D9). Each is a
// simulated adapter in the prototype.
type EvidenceSource string

const (
	SourceDomesticTransfer  EvidenceSource = "DOMESTIC_TRANSFER"  // UTR-style reference
	SourceMandateDebit      EvidenceSource = "MANDATE_DEBIT"      // mandate debit reference
	SourceCrossBorderUETR   EvidenceSource = "CROSS_BORDER_UETR"  // cross-border UETR
	SourceExportRealisation EvidenceSource = "EXPORT_REALISATION" // realisation certificate reference
)

// EvidenceSources is every source, for validation.
var EvidenceSources = []EvidenceSource{SourceDomesticTransfer, SourceMandateDebit, SourceCrossBorderUETR, SourceExportRealisation}

// EvidenceStatus is the two-sided state of payment evidence.
type EvidenceStatus string

const (
	EvidencePending   EvidenceStatus = "PENDING"   // reported by the payer
	EvidenceConfirmed EvidenceStatus = "CONFIRMED" // confirmed by the payee; claims released
	EvidenceRejected  EvidenceStatus = "REJECTED"  // rejected by the payee
)

// PaymentEvidence is a payer's report that it paid, awaiting the payee.
// Field names follow ISO 20022 shapes (Dbtr, Cdtr, Amt) without claiming
// compliance.
type PaymentEvidence struct {
	Base
	ReceivableID string         `json:"receivableId"`
	Dbtr         string         `json:"dbtr"` // payer participant ID
	Cdtr         string         `json:"cdtr"` // payee participant ID
	Amt          Amt            `json:"amt"`
	Source       EvidenceSource `json:"source"`
	// RefHash is the keyed hash of the rail's reference (UTR, UETR, ...).
	RefHash string         `json:"refHash"`
	Status  EvidenceStatus `json:"status"`
	// ResolvedAt is when the payee confirmed or rejected it (RFC 3339).
	ResolvedAt string `json:"resolvedAt,omitempty"`
	// Closed lists the claims (including guarantee cover) closed on
	// confirmation, in the order they were closed.
	Closed []string `json:"closed,omitempty"`
}

// PaymentRef reserves a payment reference so it is used once (B6). Its ID
// is the reference hash.
type PaymentRef struct {
	Base
	EvidenceID string `json:"evidenceId"`
}

// ---------------------------------------------------------------------------
// Reference rates (D7)

// RateFix is a reference exchange rate attested on the ledger by the
// Network organisation's rate publisher. Chaincode reads rates by key,
// never from the internet, so every endorser computes the same result.
// Rates are for valuation only: Capital Jaal never quotes or deals FX.
type RateFix struct {
	Base
	// Pair is "<CCY>/INR"; the rate is INR per one unit of CCY.
	Pair string `json:"pair"`
	// RateMicros is the rate x 1,000,000 (e.g. 83.25 -> 83250000).
	RateMicros int64  `json:"rateMicros"`
	AsOf       string `json:"asOf"`   // RFC 3339
	Source     string `json:"source"` // label of the publishing role, e.g. "NETWORK-REF"
}

// ---------------------------------------------------------------------------
// Audit (B15)

// Change is one record written by a transaction.
type Change struct {
	Doc     string `json:"doc"`
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Action  string `json:"action"` // CREATE, UPDATE, DELETE
}

// AuditEvent is the single chaincode event every writing transaction emits.
// The same record is also written to state at AuditKey(ws, txID), so every
// organisation's own SQL state database holds the full trail (B15), and the
// API can tell its own database has caught up by one point read (T4).
type AuditEvent struct {
	Doc      string   `json:"doc"` // always DocAudit
	WS       string   `json:"ws"`
	TxID     string   `json:"txId"`
	Fn       string   `json:"fn"`
	Actor    string   `json:"actor"` // participant ID
	ActorMSP string   `json:"actorMsp"`
	At       string   `json:"at"`
	Summary  string   `json:"summary"`
	Changes  []Change `json:"changes"`
}

// AuditEventName is the chaincode event name for AuditEvent.
const AuditEventName = "jaal.audit"
