package model

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"

	"capitaljaal/chaincode/codes"
)

// Keys are deterministic so the chaincode only ever does point reads.
// Shape: <PREFIX>~<workspace>~<id>. "~" never appears in a workspace or ID.
const sep = "~"

func key(prefix, ws, id string) string { return prefix + sep + ws + sep + id }

func OrgAdminKey(ws, mspID string) string       { return key("ORG", ws, mspID) }
func ParticipantKey(ws, id string) string       { return key("PTC", ws, id) }
func IdentityKey(ws, identityKey string) string { return key("IDN", ws, identityKey) }
func ConfigKey(ws string) string                { return key("CFG", ws, "config") }
func ReceivableKey(ws, id string) string        { return key("RCV", ws, id) }
func InvoiceFPKey(ws, fingerprint string) string {
	return key("IFP", ws, fingerprint)
}
func ConsentKey(ws, receivableID, lender string) string {
	return key("CNS", ws, receivableID+"."+lender)
}
func ClaimKey(ws, id string) string           { return key("CLM", ws, id) }
func GuaranteeKey(ws, id string) string       { return key("GTE", ws, id) }
func EvidenceKey(ws, id string) string        { return key("EVD", ws, id) }
func PaymentRefKey(ws, refHash string) string { return key("REF", ws, refHash) }
func RateFixKey(ws, pair string) string       { return key("RTE", ws, pair) }
func AuditKey(ws, txID string) string         { return key("AUD", ws, txID) }

// TermsKey is the private-collection key of a claim's terms.
func TermsKey(ws, claimID string) string { return key("TRM", ws, claimID) }

// TermsCollection is the private collection a lender org's terms live in.
// Only BankA and BankB have one; each is shared with Trade.
func TermsCollection(mspID string) (string, bool) {
	switch mspID {
	case "BankAMSP":
		return "bankATerms", true
	case "BankBMSP":
		return "bankBTerms", true
	}
	return "", false
}

var (
	idShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	fpShape = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidID checks a workspace or record ID: short, no separators.
func ValidID(field, id string) error {
	if !idShape.MatchString(id) {
		return codes.New(codes.BadRequest, "%s %q must be 1-64 of [A-Za-z0-9_.-]", field, id)
	}
	return nil
}

// ValidDigest checks a lowercase hex SHA-256 (fingerprints, digests, hashes).
func ValidDigest(field, d string) error {
	if !fpShape.MatchString(d) {
		return codes.New(codes.BadRequest, "%s must be 64 lowercase hex characters", field)
	}
	return nil
}

// NewID derives a record ID from the transaction ID and a short tag, so
// every endorser derives the same ID and IDs never collide across
// transactions.
func NewID(prefix, txID, tag string) string {
	h := sha256.Sum256([]byte(txID + "/" + tag))
	return prefix + "-" + strings.ToUpper(hex.EncodeToString(h[:6]))
}

// ---------------------------------------------------------------------------
// Time. All times are UTC RFC 3339 strings derived from the transaction
// timestamp; dates are YYYY-MM-DD.

// Stamp formats a transaction time.
func Stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ParseStamp parses an RFC 3339 time.
func ParseStamp(field, s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, codes.New(codes.BadRequest, "%s %q is not RFC 3339", field, s)
	}
	return t.UTC(), nil
}

// ParseDate parses a YYYY-MM-DD date.
func ParseDate(field, s string) (time.Time, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}, codes.New(codes.BadRequest, "%s %q is not YYYY-MM-DD", field, s)
	}
	return t, nil
}

// Before reports whether RFC 3339 time a is strictly before b. Unparseable
// input counts as not before, which fails closed for expiry checks.
func Before(a, b string) bool {
	ta, err1 := time.Parse(time.RFC3339, a)
	tb, err2 := time.Parse(time.RFC3339, b)
	return err1 == nil && err2 == nil && ta.Before(tb)
}

// PastDue reports whether the invoice due date (YYYY-MM-DD) has passed at
// transaction time now: an invoice is still current on its due date.
func PastDue(dueDate string, now time.Time) bool {
	d, err := time.Parse(time.DateOnly, dueDate)
	if err != nil {
		return true // fail closed
	}
	return now.UTC().After(d.Add(24*time.Hour - time.Nanosecond))
}
