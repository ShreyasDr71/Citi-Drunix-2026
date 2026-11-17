// Package codes is Capital Jaal's catalogue of outcome codes.
//
// Every refusal the network can give has exactly one code here, with a
// plain-language reason. The API returns the code; the UI shows the reason.
// A code is never invented at a call site: an unknown code is a bug, and
// CodeOf reports it as INTERNAL.
package codes

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Code is a stable, machine-readable outcome code.
type Code string

// Phase says where in the transaction flow a code is produced.
type Phase string

const (
	// Endorse: the chaincode refused the proposal, so nothing was ordered.
	Endorse Phase = "ENDORSE"
	// Commit: the transaction was ordered, then marked invalid by the
	// Committing Peer or its Validation Service.
	Commit Phase = "COMMIT"
)

// Info describes one code.
type Info struct {
	Phase  Phase  `json:"phase"`
	Reason string `json:"reason"`
}

// Rejection codes. Grouped as in the parity checklist.
const (
	// Generic.
	AlreadyExists  Code = "ALREADY_EXISTS"
	BadRequest     Code = "BAD_REQUEST"
	Internal       Code = "INTERNAL"
	InvalidAmount  Code = "INVALID_AMOUNT"
	InvalidState   Code = "INVALID_STATE"
	NotFound       Code = "NOT_FOUND"
	UnknownFunc    Code = "UNKNOWN_FUNCTION"
	StaleVersion   Code = "STALE_VERSION"
	StateNotJSON   Code = "STATE_VALUE_NOT_JSON"
	ExceedsClaimed Code = "EXCEEDS_CLAIMED"

	// Identity and roles (T3).
	UnregisteredIdentity Code = "UNREGISTERED_IDENTITY"
	AdminRequired        Code = "ADMIN_REQUIRED"
	RoleNotPermitted     Code = "ROLE_NOT_PERMITTED"
	IdentityRegistered   Code = "IDENTITY_ALREADY_REGISTERED"
	WrongParticipantRole Code = "WRONG_PARTICIPANT_ROLE"
	UnknownParticipant   Code = "UNKNOWN_PARTICIPANT"
	NotAParty            Code = "NOT_A_PARTY"

	// Receivables (B1, B3, B4, B10).
	InsufficientAvailable   Code = "INSUFFICIENT_AVAILABLE"
	NotTheBuyer             Code = "NOT_THE_BUYER"
	NotTheSupplier          Code = "NOT_THE_SUPPLIER"
	ReceivableNotEligible   Code = "RECEIVABLE_NOT_ELIGIBLE"
	ReceivablePastDue       Code = "RECEIVABLE_PAST_DUE"
	ReceivableDisputed      Code = "RECEIVABLE_DISPUTED"
	NotAuthorisedBySupplier Code = "NOT_AUTHORISED_BY_SUPPLIER"
	DuplicateInvoice        Code = "DUPLICATE_INVOICE"
	HasEncumbrances         Code = "HAS_ENCUMBRANCES"
	CancelNotPermitted      Code = "CANCEL_NOT_PERMITTED"
	UnsupportedCurrency     Code = "UNSUPPORTED_CURRENCY"

	// Claims and reservations (B8, B9).
	ClaimNotFound           Code = "CLAIM_NOT_FOUND"
	NotTheHolder            Code = "NOT_THE_HOLDER"
	ExceedsOutstanding      Code = "EXCEEDS_OUTSTANDING"
	AssignedToFinancier     Code = "ASSIGNED_TO_FINANCIER"
	ReservationNotFound     Code = "RESERVATION_NOT_FOUND"
	ReservationExpired      Code = "RESERVATION_EXPIRED"
	ReservationNotExpired   Code = "RESERVATION_NOT_EXPIRED"
	TooManyOpenReservations Code = "TOO_MANY_OPEN_RESERVATIONS"
	ExceedsReservation      Code = "EXCEEDS_RESERVATION"
	PledgeExceedsAvailable  Code = "PLEDGE_EXCEEDS_AVAILABLE"

	// Guarantees (B5).
	GuaranteeNotFound          Code = "GUARANTEE_NOT_FOUND"
	GuaranteeCoverageExhausted Code = "GUARANTEE_COVERAGE_EXHAUSTED"
	CoverageRatioExceeded      Code = "COVERAGE_RATIO_EXCEEDED"
	GuaranteeAlreadyAttached   Code = "GUARANTEE_ALREADY_ATTACHED"
	GuaranteeMSMEMismatch      Code = "GUARANTEE_MSME_MISMATCH"
	NotTheBeneficiary          Code = "NOT_THE_BENEFICIARY"
	GuaranteeNotActive         Code = "GUARANTEE_NOT_ACTIVE"
	GuaranteeNotTransferable   Code = "GUARANTEE_NOT_TRANSFERABLE"

	// Payment evidence (B6).
	SettlementNotFound        Code = "SETTLEMENT_NOT_FOUND"
	DuplicatePaymentReference Code = "DUPLICATE_PAYMENT_REFERENCE"
	PayeeNotEntitled          Code = "PAYEE_NOT_ENTITLED"
	NotThePayee               Code = "NOT_THE_PAYEE"
	SettlementAlreadyApplied  Code = "SETTLEMENT_ALREADY_APPLIED"
	SettlementPending         Code = "SETTLEMENT_PENDING"
	NotYetDue                 Code = "NOT_YET_DUE"

	// Private terms (B13).
	TermsHashMismatch      Code = "TERMS_HASH_MISMATCH"
	PrivateDataUnavailable Code = "PRIVATE_DATA_UNAVAILABLE"

	// Foreign currency (D7).
	HedgeExceedsExposure Code = "HEDGE_EXCEEDS_EXPOSURE"
	HedgeNotFound        Code = "HEDGE_NOT_FOUND"
	RateNotAttested      Code = "RATE_NOT_ATTESTED"
	RateStale            Code = "RATE_STALE"
	CurrencyMismatch     Code = "CURRENCY_MISMATCH"
	RealisationMismatch  Code = "REALISATION_MISMATCH"

	// Produced at commit, not by the chaincode.
	MVCCReadConflict         Code = "MVCC_READ_CONFLICT"
	EndorsementPolicyFailure Code = "ENDORSEMENT_POLICY_FAILURE"
)

var catalogue = map[Code]Info{
	AlreadyExists:  {Endorse, "A record with this identifier already exists."},
	BadRequest:     {Endorse, "The request is malformed or missing a field."},
	Internal:       {Endorse, "An unexpected internal error; nothing was written."},
	InvalidAmount:  {Endorse, "The amount must be a positive whole number of minor units."},
	InvalidState:   {Endorse, "The record is not in a state that allows this action."},
	NotFound:       {Endorse, "No such record."},
	UnknownFunc:    {Endorse, "The chaincode has no such function."},
	StaleVersion:   {Endorse, "The record changed since you last read it; reload and try again."},
	StateNotJSON:   {Endorse, "Refused before ordering: Drunix state values must be JSON."},
	ExceedsClaimed: {Endorse, "Cannot release more than is currently claimed."},

	UnregisteredIdentity: {Endorse, "This certificate is not registered as a participant."},
	AdminRequired:        {Endorse, "Only an organisation administrator may do this."},
	RoleNotPermitted:     {Endorse, "This participant's role may not perform this action."},
	IdentityRegistered:   {Endorse, "This certificate is already registered."},
	WrongParticipantRole: {Endorse, "The named participant does not have the role this action needs."},
	UnknownParticipant:   {Endorse, "The named participant does not exist."},
	NotAParty:            {Endorse, "You are not a party to this record."},

	InsufficientAvailable:   {Endorse, "Claimed value would exceed what is still available on the invoice."},
	NotTheBuyer:             {Endorse, "Only the invoice's named buyer may do this."},
	NotTheSupplier:          {Endorse, "Only the invoice's supplier may do this."},
	ReceivableNotEligible:   {Endorse, "The invoice is not accepted, or has been cancelled or closed."},
	ReceivablePastDue:       {Endorse, "The invoice is past its due date."},
	ReceivableDisputed:      {Endorse, "The buyer has disputed the invoice; new claims are frozen."},
	NotAuthorisedBySupplier: {Endorse, "The supplier has not consented to this lender for this purpose."},
	DuplicateInvoice:        {Endorse, "This invoice is already registered on the network."},
	HasEncumbrances:         {Endorse, "The invoice still has open claims against it."},
	CancelNotPermitted:      {Endorse, "This record cannot be cancelled in its current state."},
	UnsupportedCurrency:     {Endorse, "No attested exchange rate exists for this currency."},

	ClaimNotFound:           {Endorse, "No such claim."},
	NotTheHolder:            {Endorse, "Only the claim's current holder may do this."},
	ExceedsOutstanding:      {Endorse, "The amount is more than is outstanding on the claim."},
	AssignedToFinancier:     {Endorse, "The invoice is assigned to a financier; payment must go to the holder."},
	ReservationNotFound:     {Endorse, "No such reservation."},
	ReservationExpired:      {Endorse, "The reservation has expired."},
	ReservationNotExpired:   {Endorse, "The reservation has not expired yet."},
	TooManyOpenReservations: {Endorse, "This invoice already has the maximum number of open reservations."},
	ExceedsReservation:      {Endorse, "Cannot commit more than was reserved."},
	PledgeExceedsAvailable:  {Endorse, "The charge (hypothecation) would exceed what is still available on the invoice."},

	GuaranteeNotFound:          {Endorse, "No such guarantee."},
	GuaranteeCoverageExhausted: {Endorse, "The guarantee does not have enough cover left."},
	CoverageRatioExceeded:      {Endorse, "The cover asked for exceeds the guarantee's maximum ratio of the claim."},
	GuaranteeAlreadyAttached:   {Endorse, "This claim already has a guarantee attached."},
	GuaranteeMSMEMismatch:      {Endorse, "The guarantee was issued for a different MSME."},
	NotTheBeneficiary:          {Endorse, "Only the guarantee's beneficiary may draw on it."},
	GuaranteeNotActive:         {Endorse, "The guarantee is expired or withdrawn."},
	GuaranteeNotTransferable:   {Endorse, "This guarantee cannot move with a transferred claim."},

	SettlementNotFound:        {Endorse, "No such payment evidence."},
	DuplicatePaymentReference: {Endorse, "This payment reference has already been used."},
	PayeeNotEntitled:          {Endorse, "The payee is not entitled to this payment."},
	NotThePayee:               {Endorse, "Only the payee may confirm or reject this payment evidence."},
	SettlementAlreadyApplied:  {Endorse, "This payment evidence has already been confirmed or rejected."},
	SettlementPending:         {Endorse, "Payment evidence is awaiting confirmation; the claim cannot change hands."},
	NotYetDue:                 {Endorse, "The invoice is not due yet."},

	TermsHashMismatch:      {Endorse, "The private terms do not match the hash on the shared ledger."},
	PrivateDataUnavailable: {Endorse, "Your organisation is not a member of this private collection."},

	HedgeExceedsExposure: {Endorse, "Hedges across all banks would exceed the open foreign-currency exposure."},
	HedgeNotFound:        {Endorse, "No such hedge."},
	RateNotAttested:      {Endorse, "No reference rate has been attested for this currency pair."},
	RateStale:            {Endorse, "The latest attested reference rate is too old."},
	CurrencyMismatch:     {Endorse, "The currency does not match the invoice's currency."},
	RealisationMismatch:  {Endorse, "The realised amount does not match what is outstanding."},

	MVCCReadConflict:         {Commit, "Another transaction changed the same record first; this one lost the race."},
	EndorsementPolicyFailure: {Commit, "Not enough organisations endorsed the transaction."},
}

// Lookup returns the catalogue entry for c.
func Lookup(c Code) (Info, bool) {
	i, ok := catalogue[c]
	return i, ok
}

// All returns every code, sorted.
func All() []Code {
	out := make([]Code, 0, len(catalogue))
	for c := range catalogue {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// Error is a refusal carrying a catalogued code.
type Error struct {
	Code   Code   `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// New returns an Error with a formatted detail.
func New(c Code, format string, args ...any) *Error {
	return &Error{Code: c, Detail: fmt.Sprintf(format, args...)}
}

// Of returns an Error with no detail; handy as a sentinel for errors.Is.
func Of(c Code) *Error { return &Error{Code: c} }

func (e *Error) Error() string {
	if e.Detail == "" {
		return string(e.Code)
	}
	return string(e.Code) + ": " + e.Detail
}

// Is matches any *Error with the same code, so sentinels work with errors.Is.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// JSON is the wire form returned in a chaincode error message.
func (e *Error) JSON() string {
	b, _ := json.Marshal(e) // cannot fail: two strings
	return string(b)
}

// CodeOf extracts the code from err. Anything uncatalogued is INTERNAL.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		if _, ok := catalogue[e.Code]; ok {
			return e.Code
		}
	}
	return Internal
}

// Wrap turns any error into an *Error, keeping a catalogued code or
// reporting INTERNAL with the original message as detail.
func Wrap(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		if _, ok := catalogue[e.Code]; ok {
			return e
		}
	}
	return New(Internal, "%v", err)
}

// Parse reads the wire form back. Used by the API and by tests.
func Parse(msg string) *Error {
	var e Error
	if err := json.Unmarshal([]byte(msg), &e); err != nil || e.Code == "" {
		return New(Internal, "%s", msg)
	}
	return &e
}
