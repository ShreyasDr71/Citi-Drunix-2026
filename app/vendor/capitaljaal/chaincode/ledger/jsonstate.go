// Package ledger is the only way chaincode writes state.
//
// Drunix keeps world state in YugabyteDB with values in a JSON column. A value
// that is not valid JSON fails the SQL write at commit time, and the Committing
// Peer then cannot load the channel at all: one bad write halts every org's
// ledger at that block. So every write goes through these functions, which
// refuse anything that is not JSON before it can be endorsed.
package ledger

import (
	"encoding/json"

	"capitaljaal/chaincode/codes"
)

// ErrNotJSON is returned when a value would poison the Drunix SQL state DB.
var ErrNotJSON = codes.Of(codes.StateNotJSON)

// StateWriter is the subset of the chaincode stub used for public writes.
type StateWriter interface {
	PutState(key string, value []byte) error
}

// PrivateWriter is the subset of the chaincode stub used for private writes.
type PrivateWriter interface {
	PutPrivateData(collection, key string, value []byte) error
}

// PutJSON marshals v and writes it to public state.
func PutJSON(s StateWriter, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return codes.New(codes.StateNotJSON, "%v", err)
	}
	return s.PutState(key, b)
}

// PutRaw writes already-encoded bytes, only if they are valid JSON.
func PutRaw(s StateWriter, key string, b []byte) error {
	if !json.Valid(b) {
		return ErrNotJSON
	}
	return s.PutState(key, b)
}

// PutPrivateRaw writes already-encoded bytes to a collection, only if valid JSON.
func PutPrivateRaw(s PrivateWriter, collection, key string, b []byte) error {
	if !json.Valid(b) {
		return ErrNotJSON
	}
	return s.PutPrivateData(collection, key, b)
}
