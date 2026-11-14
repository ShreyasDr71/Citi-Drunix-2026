// Package memledger is an in-memory ledger that behaves like Drunix where
// it matters for correctness, so chaincode tests mean something:
//
//   - Simulate, then order, then validate: a transaction records the version
//     of every key it read (including keys that were absent) and is marked
//     MVCC_READ_CONFLICT at commit if any of them changed in the meantime.
//     Two lenders racing for one invoice behave exactly as on the network.
//   - No read-your-writes: GetState inside a transaction returns committed
//     state, never the transaction's own pending writes (as in Fabric).
//   - Values must be JSON. A non-JSON value reaching commit halts the ledger,
//     as it halts a Drunix Committing Peer; every later commit fails.
//   - Stored JSON comes back re-encoded, as from Drunix's JSON column, so
//     code that byte-compares stored values fails here too.
//   - Private collections have members; a non-member gets an error from
//     GetPrivateData and only the hash from GetPrivateDataHash.
//   - One chaincode event per transaction; the last SetEvent wins.
//
// It is a test double, so it favours clarity over speed, but it is safe for
// concurrent use.
package memledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/ledger"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// ErrHalted means a non-JSON value was committed and the ledger stopped.
var ErrHalted = errors.New("LEDGER_HALTED: a non-JSON value reached commit")

// version identifies a committed write: block number and position in it.
type version struct{ block, tx uint64 }

type entry struct {
	value []byte
	ver   version
}

// Ledger is the committed world state of one channel.
type Ledger struct {
	mu      sync.Mutex
	state   map[string]entry
	private map[string]map[string]entry // collection -> key -> entry
	members map[string]map[string]bool  // collection -> MSP IDs
	height  uint64
	halted  bool
	events  []Event
	seq     uint64
}

// Event is a committed chaincode event.
type Event struct {
	Block   uint64
	TxID    string
	Name    string
	Payload []byte
}

// New returns an empty ledger. collections maps each private collection to
// its member organisations.
func New(collections map[string][]string) *Ledger {
	l := &Ledger{
		state:   map[string]entry{},
		private: map[string]map[string]entry{},
		members: map[string]map[string]bool{},
	}
	for c, orgs := range collections {
		l.private[c] = map[string]entry{}
		l.members[c] = map[string]bool{}
		for _, o := range orgs {
			l.members[c][o] = true
		}
	}
	return l
}

// Height is the number of committed blocks.
func (l *Ledger) Height() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.height
}

// Events returns every committed event, oldest first.
func (l *Ledger) Events() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Event(nil), l.events...)
}

// Committed returns a key's committed public value, or nil.
func (l *Ledger) Committed(key string) []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.state[key]; ok {
		return append([]byte(nil), e.value...)
	}
	return nil
}

// CommittedPrivate returns a committed private value, or nil. Test
// inspection only: it ignores membership.
func (l *Ledger) CommittedPrivate(collection, key string) []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.private[collection][key]; ok {
		return append([]byte(nil), e.value...)
	}
	return nil
}

// Caller describes who submits a transaction and when.
type Caller struct {
	MSPID     string
	Cert      []byte
	At        time.Time
	Transient map[string][]byte
}

// NewTx starts simulating a transaction against the current committed state.
func (l *Ledger) NewTx(c Caller, fn string, args ...string) *Tx {
	l.mu.Lock()
	l.seq++
	id := fmt.Sprintf("%064x", sha256.Sum256(fmt.Appendf(nil, "tx-%d-%s", l.seq, fn)))
	l.mu.Unlock()
	return &Tx{
		l: l, id: id, caller: c, fn: fn, args: args,
		reads:      map[string]version{},
		writes:     map[string][]byte{},
		privReads:  map[string]version{},
		privWrites: map[string][]byte{},
	}
}

// Tx is one transaction being simulated. It implements ledger.Stub.
type Tx struct {
	l      *Ledger
	id     string
	caller Caller
	fn     string
	args   []string

	reads      map[string]version // key -> version read (zero = absent)
	writes     map[string][]byte  // key -> value (nil = delete)
	privReads  map[string]version // collection/key
	privWrites map[string][]byte  // collection/key -> value (nil = delete)
	event      *Event
}

var _ ledger.Stub = (*Tx)(nil)

func (t *Tx) GetFunctionAndParameters() (string, []string) { return t.fn, t.args }
func (t *Tx) GetTxID() string                              { return t.id }
func (t *Tx) GetTxTimestamp() (*timestamppb.Timestamp, error) {
	return timestamppb.New(t.caller.At), nil
}
func (t *Tx) GetCreator() ([]byte, error) {
	return ledger.Creator(t.caller.MSPID, t.caller.Cert), nil
}
func (t *Tx) GetTransient() (map[string][]byte, error) { return t.caller.Transient, nil }

// GetState returns the committed value and records the read version.
func (t *Tx) GetState(key string) ([]byte, error) {
	if key == "" {
		return nil, errors.New("empty key")
	}
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	e, ok := t.l.state[key]
	if _, seen := t.reads[key]; !seen {
		t.reads[key] = e.ver // zero version if absent: a phantom guard
	}
	if !ok {
		return nil, nil
	}
	return append([]byte(nil), e.value...), nil
}

func (t *Tx) PutState(key string, value []byte) error {
	if key == "" {
		return errors.New("empty key")
	}
	if value == nil {
		value = []byte{}
	}
	t.writes[key] = append([]byte(nil), value...)
	return nil
}

func (t *Tx) DelState(key string) error {
	if key == "" {
		return errors.New("empty key")
	}
	t.writes[key] = nil
	return nil
}

func (t *Tx) member(collection string) error {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	m, ok := t.l.members[collection]
	if !ok {
		return fmt.Errorf("collection %s not defined", collection)
	}
	if !m[t.caller.MSPID] {
		return fmt.Errorf("tx creator does not have read access permission on privatedata in chaincodeName:jaal collectionName: %s", collection)
	}
	return nil
}

func (t *Tx) GetPrivateData(collection, key string) ([]byte, error) {
	if err := t.member(collection); err != nil {
		return nil, err
	}
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	e, ok := t.l.private[collection][key]
	ck := collection + "/" + key
	if _, seen := t.privReads[ck]; !seen {
		t.privReads[ck] = e.ver
	}
	if !ok {
		return nil, nil
	}
	return append([]byte(nil), e.value...), nil
}

// GetPrivateDataHash is open to every org, as in Fabric. It hashes the bytes
// as written at endorsement, so it stays stable under re-encoding.
func (t *Tx) GetPrivateDataHash(collection, key string) ([]byte, error) {
	t.l.mu.Lock()
	defer t.l.mu.Unlock()
	coll, ok := t.l.private[collection]
	if !ok {
		return nil, fmt.Errorf("collection %s not defined", collection)
	}
	e, ok := coll[key]
	if !ok {
		return nil, nil
	}
	h := sha256.Sum256(e.value)
	return h[:], nil
}

func (t *Tx) PutPrivateData(collection, key string, value []byte) error {
	if err := t.member(collection); err != nil {
		return err
	}
	if value == nil {
		value = []byte{}
	}
	t.privWrites[collection+"/"+key] = append([]byte(nil), value...)
	return nil
}

func (t *Tx) SetEvent(name string, payload []byte) error {
	if name == "" {
		return errors.New("event name is empty")
	}
	t.event = &Event{TxID: t.id, Name: name, Payload: append([]byte(nil), payload...)}
	return nil
}

// Writes reports whether the transaction wrote anything.
func (t *Tx) Writes() bool { return len(t.writes)+len(t.privWrites) > 0 }

// Event returns the transaction's pending event, if any.
func (t *Tx) Event() *Event { return t.event }

// Result is the validation outcome of one ordered transaction.
type Result struct {
	TxID  string
	Block uint64
	// Code is "" for a valid transaction, else MVCC_READ_CONFLICT.
	Code codes.Code
}

// Commit orders tx alone into a new block.
func (l *Ledger) Commit(tx *Tx) (Result, error) {
	rs, err := l.CommitBlock(tx)
	if err != nil {
		return Result{}, err
	}
	return rs[0], nil
}

// CommitBlock orders txs, in the given order, into one block and validates
// each against the state left by the ones before it. This is how a race
// plays out on the network: both simulate against the same state, the
// orderer puts one first, and the other fails its read-version check.
func (l *Ledger) CommitBlock(txs ...*Tx) ([]Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.halted {
		return nil, ErrHalted
	}
	l.height++
	blk := l.height
	out := make([]Result, len(txs))
	for i, tx := range txs {
		out[i] = Result{TxID: tx.id, Block: blk}
		if l.conflict(tx) {
			out[i].Code = codes.MVCCReadConflict
			continue
		}
		ver := version{block: blk, tx: uint64(i) + 1}
		for k, v := range tx.writes {
			if v == nil {
				delete(l.state, k)
				continue
			}
			norm, ok := normalise(v)
			if !ok {
				l.halted = true // the SQL write fails; the peer cannot continue
				return out[:i], ErrHalted
			}
			l.state[k] = entry{value: norm, ver: ver}
		}
		for ck, v := range tx.privWrites {
			coll, key := splitCK(ck)
			if v == nil {
				delete(l.private[coll], key)
				continue
			}
			if !json.Valid(v) {
				l.halted = true
				return out[:i], ErrHalted
			}
			l.private[coll][key] = entry{value: v, ver: ver}
		}
		if tx.event != nil {
			ev := *tx.event
			ev.Block = blk
			l.events = append(l.events, ev)
		}
	}
	return out, nil
}

func (l *Ledger) conflict(tx *Tx) bool {
	for k, v := range tx.reads {
		if l.state[k].ver != v {
			return true
		}
	}
	for ck, v := range tx.privReads {
		coll, key := splitCK(ck)
		if l.private[coll][key].ver != v {
			return true
		}
	}
	return false
}

func splitCK(ck string) (string, string) {
	i := bytes.IndexByte([]byte(ck), '/')
	return ck[:i], ck[i+1:]
}

// normalise re-encodes JSON the way a JSON column hands it back: keys
// sorted and whitespace changed. It returns false for non-JSON.
func normalise(v []byte) ([]byte, bool) {
	var x any
	d := json.NewDecoder(bytes.NewReader(v))
	d.UseNumber()
	if err := d.Decode(&x); err != nil || d.More() {
		return nil, false
	}
	b, err := json.Marshal(x)
	if err != nil {
		return nil, false
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b, "", " "); err != nil {
		return nil, false
	}
	return out.Bytes(), true
}
