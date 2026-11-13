// Package policy builds key-level (state-based) endorsement policies.
//
// In Fabric, and therefore Drunix, a key-level policy replaces the chaincode
// policy for that key. To keep "any 3 of the 4 organisations" and add "the
// claim holder's organisation must agree", the key-level policy has to say both:
//
//	AND(holder.peer, OutOf(quorum, org1.peer, ..., orgN.peer))
package policy

import (
	"fmt"

	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"google.golang.org/protobuf/proto"
)

// HolderPolicy returns a marshalled SignaturePolicyEnvelope requiring the
// holder org's peer AND any quorum of the given orgs' peers.
func HolderPolicy(holder string, orgs []string, quorum int32) ([]byte, error) {
	if quorum < 1 || int(quorum) > len(orgs) {
		return nil, fmt.Errorf("quorum %d out of range 1..%d", quorum, len(orgs))
	}
	holderIdx := -1
	ids := make([]*msp.MSPPrincipal, len(orgs))
	any := make([]*common.SignaturePolicy, len(orgs))
	for i, o := range orgs {
		role, err := proto.Marshal(&msp.MSPRole{MspIdentifier: o, Role: msp.MSPRole_PEER})
		if err != nil {
			return nil, err
		}
		ids[i] = &msp.MSPPrincipal{PrincipalClassification: msp.MSPPrincipal_ROLE, Principal: role}
		any[i] = signedBy(int32(i))
		if o == holder {
			holderIdx = i
		}
	}
	if holderIdx < 0 {
		return nil, fmt.Errorf("holder %q is not a network organisation", holder)
	}
	env := &common.SignaturePolicyEnvelope{
		Version:    0,
		Identities: ids,
		Rule:       nOutOf(2, signedBy(int32(holderIdx)), nOutOf(quorum, any...)),
	}
	return proto.Marshal(env)
}

func signedBy(i int32) *common.SignaturePolicy {
	return &common.SignaturePolicy{Type: &common.SignaturePolicy_SignedBy{SignedBy: i}}
}

func nOutOf(n int32, rules ...*common.SignaturePolicy) *common.SignaturePolicy {
	return &common.SignaturePolicy{Type: &common.SignaturePolicy_NOutOf_{NOutOf: &common.SignaturePolicy_NOutOf{N: n, Rules: rules}}}
}
