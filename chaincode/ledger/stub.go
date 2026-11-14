package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"capitaljaal/chaincode/codes"

	"github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Stub is the part of the Fabric chaincode stub that Capital Jaal uses.
// shim.ChaincodeStubInterface satisfies it, and so does memledger.Tx, so the
// business rules run unchanged on Drunix and in unit tests.
//
// Range and rich queries are deliberately absent: on Drunix the range scan
// is a case-insensitive substring match capped at 10 rows, so the chaincode
// uses point reads on deterministic keys only. Lists come from the API's SQL
// read model.
type Stub interface {
	GetFunctionAndParameters() (string, []string)
	GetTxID() string
	GetTxTimestamp() (*timestamppb.Timestamp, error)
	GetCreator() ([]byte, error)
	GetTransient() (map[string][]byte, error)

	GetState(key string) ([]byte, error)
	PutState(key string, value []byte) error
	DelState(key string) error

	GetPrivateData(collection, key string) ([]byte, error)
	GetPrivateDataHash(collection, key string) ([]byte, error)
	PutPrivateData(collection, key string, value []byte) error

	SetEvent(name string, payload []byte) error
}

// GetJSON point-reads key into v. found is false when the key is absent.
//
// Note: as in Fabric, a read inside a transaction never sees that same
// transaction's writes. Business code must not write a key and read it back.
func GetJSON(s Stub, key string, v any) (found bool, err error) {
	b, err := s.GetState(key)
	if err != nil {
		return false, codes.New(codes.Internal, "read %s: %v", key, err)
	}
	if b == nil {
		return false, nil
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, codes.New(codes.Internal, "decode %s: %v", key, err)
	}
	return true, nil
}

// Exists reports whether key has a value.
func Exists(s Stub, key string) (bool, error) {
	b, err := s.GetState(key)
	if err != nil {
		return false, codes.New(codes.Internal, "read %s: %v", key, err)
	}
	return b != nil, nil
}

// Identity is the caller as the network sees it: its organisation and a
// fingerprint of its certificate. It is never a person's name.
type Identity struct {
	MSPID string `json:"mspId"`
	// CertHash is the hex SHA-256 of the PEM certificate bytes.
	CertHash string `json:"certHash"`
}

// Key is the identity's stable lookup form.
func (i Identity) Key() string { return i.MSPID + ":" + i.CertHash }

// Caller decodes the transaction creator into an Identity.
func Caller(s Stub) (Identity, error) {
	b, err := s.GetCreator()
	if err != nil {
		return Identity{}, codes.New(codes.Internal, "creator: %v", err)
	}
	return IdentityFromCreator(b)
}

// IdentityFromCreator decodes a serialized msp.SerializedIdentity.
func IdentityFromCreator(b []byte) (Identity, error) {
	var sid msp.SerializedIdentity
	if err := proto.Unmarshal(b, &sid); err != nil || sid.Mspid == "" || len(sid.IdBytes) == 0 {
		return Identity{}, codes.New(codes.UnregisteredIdentity, "creator is not a serialized identity")
	}
	h := sha256.Sum256(sid.IdBytes)
	return Identity{MSPID: sid.Mspid, CertHash: hex.EncodeToString(h[:])}, nil
}

// Creator encodes an MSP ID and certificate bytes the way Fabric does.
// Used by the in-memory ledger and tests.
func Creator(mspID string, cert []byte) []byte {
	b, _ := proto.Marshal(&msp.SerializedIdentity{Mspid: mspID, IdBytes: cert})
	return b
}
