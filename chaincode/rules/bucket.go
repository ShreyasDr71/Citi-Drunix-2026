// Package rules holds Capital Jaal's one invariant:
// everything claimed against a thing can never exceed the thing.
//
// Amounts are integer minor units (paise for INR, cents for USD).
package rules

import "errors"

var (
	ErrInvalidAmount         = errors.New("INVALID_AMOUNT")
	ErrInsufficientAvailable = errors.New("INSUFFICIENT_AVAILABLE")
	ErrExceedsClaimed        = errors.New("EXCEEDS_CLAIMED")
)

// Bucket is a capacity that claims draw down: an invoice's eligible value,
// a foreign-currency exposure, or a guarantee's cover.
type Bucket struct {
	Capacity int64 `json:"capacity"`
	Claimed  int64 `json:"claimed"`
}

// Available is what can still be claimed.
func (b Bucket) Available() int64 { return b.Capacity - b.Claimed }

// Claim draws amount from the bucket, or leaves it unchanged and returns an error.
func (b *Bucket) Claim(amount int64) error {
	if amount <= 0 {
		return ErrInvalidAmount
	}
	if amount > b.Available() {
		return ErrInsufficientAvailable
	}
	b.Claimed += amount
	return nil
}

// Release returns amount to the bucket, e.g. when a claim is settled or expires.
func (b *Bucket) Release(amount int64) error {
	if amount <= 0 {
		return ErrInvalidAmount
	}
	if amount > b.Claimed {
		return ErrExceedsClaimed
	}
	b.Claimed -= amount
	return nil
}
