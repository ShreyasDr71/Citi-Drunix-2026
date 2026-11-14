package memledger

import (
	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/ledger"
)

// Handler is chaincode logic run against a stub: what a contract function
// looks like once its peer.Response wrapper is stripped.
type Handler func(s ledger.Stub) ([]byte, error)

// Outcome is what a client sees for one submitted transaction, mirroring
// the API's four outcomes (E14) minus FAILED, which needs a real network.
type Outcome struct {
	TxID    string
	Payload []byte
	// Rejected is set when the chaincode refused at endorsement; nothing
	// was ordered.
	Rejected *codes.Error
	// Block and Invalid are set once ordered. Invalid is the commit-time
	// code, e.g. MVCC_READ_CONFLICT; "" means committed.
	Block   uint64
	Invalid codes.Code
}

// Committed reports whether the transaction changed the ledger.
func (o Outcome) Committed() bool { return o.Rejected == nil && o.Invalid == "" && o.Block > 0 }

// Code is the single code a caller acts on ("" when committed).
func (o Outcome) Code() codes.Code {
	if o.Rejected != nil {
		return o.Rejected.Code
	}
	return o.Invalid
}

// Simulate runs h as an endorser would. A refused simulation returns a
// non-nil Rejected and a nil Tx.
func (l *Ledger) Simulate(c Caller, h Handler, fn string, args ...string) (*Tx, Outcome) {
	tx := l.NewTx(c, fn, args...)
	payload, err := h(tx)
	o := Outcome{TxID: tx.id, Payload: payload}
	if err != nil {
		o.Rejected = codes.Wrap(err)
		return nil, o
	}
	return tx, o
}

// Submit simulates h and, if endorsed, commits it in its own block.
// ErrHalted is returned only if the ledger halts.
func (l *Ledger) Submit(c Caller, h Handler, fn string, args ...string) (Outcome, error) {
	tx, o := l.Simulate(c, h, fn, args...)
	if tx == nil {
		return o, nil
	}
	r, err := l.Commit(tx)
	if err != nil {
		return o, err
	}
	o.Block, o.Invalid = r.Block, r.Code
	return o, nil
}
