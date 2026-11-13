package policy

import (
	"testing"

	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"google.golang.org/protobuf/proto"
)

var orgs = []string{"BankAMSP", "BankBMSP", "TradeMSP", "NetworkMSP"}

func TestHolderPolicyShape(t *testing.T) {
	raw, err := HolderPolicy("BankBMSP", orgs, 3)
	if err != nil {
		t.Fatal(err)
	}
	var env common.SignaturePolicyEnvelope
	if err := proto.Unmarshal(raw, &env); err != nil {
		t.Fatalf("not a SignaturePolicyEnvelope: %v", err)
	}
	if len(env.Identities) != 4 {
		t.Fatalf("identities=%d, want 4", len(env.Identities))
	}
	for i, id := range env.Identities {
		var role msp.MSPRole
		if err := proto.Unmarshal(id.Principal, &role); err != nil {
			t.Fatal(err)
		}
		if role.MspIdentifier != orgs[i] || role.Role != msp.MSPRole_PEER {
			t.Fatalf("identity %d = %s/%v", i, role.MspIdentifier, role.Role)
		}
	}

	// AND(holder, OutOf(3, all four))
	top := env.Rule.GetNOutOf()
	if top == nil || top.N != 2 || len(top.Rules) != 2 {
		t.Fatalf("top rule is not AND of two: %v", env.Rule)
	}
	if got := top.Rules[0].GetSignedBy(); got != 1 { // BankBMSP is index 1
		t.Fatalf("holder rule signed by %d, want 1", got)
	}
	inner := top.Rules[1].GetNOutOf()
	if inner == nil || inner.N != 3 || len(inner.Rules) != 4 {
		t.Fatalf("inner rule is not OutOf(3, 4): %v", top.Rules[1])
	}
}

func TestHolderPolicyRejectsUnknownHolder(t *testing.T) {
	if _, err := HolderPolicy("EvilMSP", orgs, 3); err == nil {
		t.Fatal("want error for a holder outside the org list")
	}
}

func TestHolderPolicyRejectsBadQuorum(t *testing.T) {
	for _, n := range []int32{0, 5} {
		if _, err := HolderPolicy("BankAMSP", orgs, n); err == nil {
			t.Fatalf("quorum %d: want error", n)
		}
	}
}
