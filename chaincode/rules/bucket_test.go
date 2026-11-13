package rules

import (
	"errors"
	"testing"
)

func TestClaimWithinCapacity(t *testing.T) {
	b := Bucket{Capacity: 900_000}
	if err := b.Claim(600_000); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if b.Claimed != 600_000 || b.Available() != 300_000 {
		t.Fatalf("got claimed=%d available=%d", b.Claimed, b.Available())
	}
}

func TestClaimExceedingAvailableIsRejected(t *testing.T) {
	b := Bucket{Capacity: 900_000, Claimed: 600_000}
	err := b.Claim(500_000)
	if !errors.Is(err, ErrInsufficientAvailable) {
		t.Fatalf("want ErrInsufficientAvailable, got %v", err)
	}
	if b.Claimed != 600_000 {
		t.Fatalf("rejected claim changed the bucket: claimed=%d", b.Claimed)
	}
}

func TestClaimExactlyAvailableIsAllowed(t *testing.T) {
	b := Bucket{Capacity: 900_000, Claimed: 600_000}
	if err := b.Claim(300_000); err != nil {
		t.Fatalf("claim of exactly the remainder: %v", err)
	}
	if b.Available() != 0 {
		t.Fatalf("available=%d, want 0", b.Available())
	}
}

func TestNonPositiveAmountIsRejected(t *testing.T) {
	for _, amt := range []int64{0, -1} {
		b := Bucket{Capacity: 900_000}
		if err := b.Claim(amt); !errors.Is(err, ErrInvalidAmount) {
			t.Fatalf("amount %d: want ErrInvalidAmount, got %v", amt, err)
		}
	}
}

func TestReleaseReturnsCapacity(t *testing.T) {
	b := Bucket{Capacity: 900_000, Claimed: 600_000}
	if err := b.Release(200_000); err != nil {
		t.Fatalf("release: %v", err)
	}
	if b.Available() != 500_000 {
		t.Fatalf("available=%d, want 500000", b.Available())
	}
	if err := b.Release(500_000); !errors.Is(err, ErrExceedsClaimed) {
		t.Fatalf("over-release: want ErrExceedsClaimed, got %v", err)
	}
}
