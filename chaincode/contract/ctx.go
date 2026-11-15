// Package contract is Capital Jaal's business chaincode.
//
// Every function takes exactly one argument, a JSON request carrying at
// least the workspace ("ws"), and returns JSON. Invoke is the only entry
// point; it runs unchanged on Drunix (via the shim) and on memledger.
//
// The framework here guarantees, for every function:
//   - the caller is a registered participant (T3), except Bootstrap;
//   - time is the transaction timestamp, identical on every endorser;
//   - every record written gets its version bumped and its transaction
//     stamped, and a stale expectedVersion is refused (T2);
//   - a record is never read after this transaction wrote it, since on
//     Fabric the read would return the old value;
//   - every writing transaction emits exactly one audit event naming every
//     change, and stores it at AuditKey (B15). Business code cannot write
//     state any other way.
package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/ledger"
	"capitaljaal/chaincode/model"
)

// Ctx is one transaction as business code sees it.
type Ctx struct {
	stub  ledger.Stub
	Fn    string
	WS    string
	TxID  string
	Now   time.Time
	NowS  string
	Ident ledger.Identity
	// Actor is the calling participant; nil only inside Bootstrap.
	Actor *model.Participant

	summary string
	changes []model.Change
	written map[string]bool
}

// record is any ledger record: they all embed model.Base.
type record interface{ B() *model.Base }

type handler struct {
	run   func(c *Ctx, raw []byte) (any, error)
	query bool // must not write
	anon  bool // caller need not be registered
}

var fns = map[string]handler{}

// write registers a state-changing function with a typed request.
func write[R any](name string, f func(*Ctx, R) (any, error)) { register(name, f, false, false) }

// query registers a read-only function with a typed request.
func query[R any](name string, f func(*Ctx, R) (any, error)) { register(name, f, true, false) }

func register[R any](name string, f func(*Ctx, R) (any, error), q, anon bool) {
	if _, dup := fns[name]; dup {
		panic("contract: duplicate function " + name)
	}
	fns[name] = handler{query: q, anon: anon, run: func(c *Ctx, raw []byte) (any, error) {
		var req R
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		return f(c, req)
	}}
}

// Functions lists every registered function name with whether it writes.
func Functions() map[string]bool {
	out := make(map[string]bool, len(fns))
	for n, h := range fns {
		out[n] = !h.query
	}
	return out
}

// WSReq is embedded in every request.
type WSReq struct {
	WS string `json:"ws"`
}

// decode is strict: unknown fields and trailing data are refused, so a
// client typo never silently drops a field.
func decode(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return codes.New(codes.BadRequest, "request: %v", err)
	}
	if d.More() {
		return codes.New(codes.BadRequest, "request: trailing data")
	}
	return nil
}

// Invoke runs the function named in the transaction. Errors are always
// *codes.Error, so the wire form is always a catalogued code.
func Invoke(s ledger.Stub) ([]byte, error) {
	out, err := invoke(s)
	if err != nil {
		return nil, codes.Wrap(err)
	}
	return out, nil
}

func invoke(s ledger.Stub) ([]byte, error) {
	fn, args := s.GetFunctionAndParameters()
	h, ok := fns[fn]
	if !ok {
		return nil, codes.New(codes.UnknownFunc, "%q", fn)
	}
	if len(args) != 1 {
		return nil, codes.New(codes.BadRequest, "%s takes one JSON argument, got %d", fn, len(args))
	}
	var head WSReq
	if err := json.Unmarshal([]byte(args[0]), &head); err != nil {
		return nil, codes.New(codes.BadRequest, "request: %v", err)
	}
	if err := model.ValidID("ws", head.WS); err != nil {
		return nil, err
	}
	ts, err := s.GetTxTimestamp()
	if err != nil || ts == nil {
		return nil, codes.New(codes.Internal, "tx timestamp: %v", err)
	}
	id, err := ledger.Caller(s)
	if err != nil {
		return nil, err
	}
	now := ts.AsTime().UTC().Truncate(time.Second)
	c := &Ctx{
		stub: s, Fn: fn, WS: head.WS, TxID: s.GetTxID(),
		Now: now, NowS: model.Stamp(now), Ident: id,
		written: map[string]bool{},
	}
	if !h.anon {
		if err := c.resolveActor(); err != nil {
			return nil, err
		}
	}
	res, err := h.run(c, []byte(args[0]))
	if err != nil {
		return nil, err
	}
	if len(c.changes) > 0 {
		if h.query {
			return nil, codes.New(codes.Internal, "query %s wrote state", fn)
		}
		if err := c.emitAudit(); err != nil {
			return nil, err
		}
	}
	if res == nil {
		return []byte("{}"), nil
	}
	b, err := json.Marshal(res)
	if err != nil {
		return nil, codes.New(codes.Internal, "encode result: %v", err)
	}
	return b, nil
}

func (c *Ctx) resolveActor() error {
	var link model.IdentityLink
	found, err := c.get(model.IdentityKey(c.WS, c.Ident.Key()), &link)
	if err != nil {
		return err
	}
	if !found {
		return codes.New(codes.UnregisteredIdentity, "%s in workspace %s", c.Ident.MSPID, c.WS)
	}
	var p model.Participant
	found, err = c.get(model.ParticipantKey(c.WS, link.ParticipantID), &p)
	if err != nil {
		return err
	}
	if !found || p.MSPID != c.Ident.MSPID {
		return codes.New(codes.UnregisteredIdentity, "identity link is dangling or crosses organisations")
	}
	c.Actor = &p
	return nil
}

// Say sets the audit summary: one plain sentence, no personal data.
func (c *Ctx) Say(format string, args ...any) { c.summary = fmt.Sprintf(format, args...) }

func (c *Ctx) actorID() string {
	if c.Actor == nil {
		return ""
	}
	return c.Actor.ID
}

func (c *Ctx) emitAudit() error {
	ev := model.AuditEvent{
		Doc: model.DocAudit, WS: c.WS, TxID: c.TxID, Fn: c.Fn,
		Actor: c.actorID(), ActorMSP: c.Ident.MSPID, At: c.NowS,
		Summary: c.summary, Changes: c.changes,
	}
	if ev.Summary == "" {
		ev.Summary = c.Fn
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return codes.New(codes.Internal, "audit: %v", err)
	}
	if err := c.stub.SetEvent(model.AuditEventName, b); err != nil {
		return codes.New(codes.Internal, "audit: %v", err)
	}
	// The audit record is not itself listed in Changes; its key is unique to
	// the transaction, so it never conflicts with another.
	return ledger.PutJSON(c.stub, model.AuditKey(c.WS, c.TxID), ev)
}

// ---------------------------------------------------------------------------
// State access

// get point-reads key into v.
func (c *Ctx) get(key string, v any) (bool, error) {
	if c.written[key] {
		return false, codes.New(codes.Internal, "read of %s after writing it in the same transaction", key)
	}
	return ledger.GetJSON(c.stub, key, v)
}

// exists reports whether key has a value (and records the read).
func (c *Ctx) exists(key string) (bool, error) {
	if c.written[key] {
		return false, codes.New(codes.Internal, "read of %s after writing it in the same transaction", key)
	}
	return ledger.Exists(c.stub, key)
}

// create writes a new record at version 1.
func (c *Ctx) create(key, doc, id string, r record) error {
	b := r.B()
	b.Doc, b.WS, b.ID = doc, c.WS, id
	b.Version = 1
	b.CreatedAt = c.NowS
	b.UpdatedAt, b.UpdatedTx = c.NowS, c.TxID
	return c.put(key, b, r, "CREATE")
}

// update writes an existing record at its next version.
func (c *Ctx) update(key string, r record) error {
	b := r.B()
	if b.Version < 1 || b.WS != c.WS {
		return codes.New(codes.Internal, "update of %s that was never read", key)
	}
	b.Version++
	b.UpdatedAt, b.UpdatedTx = c.NowS, c.TxID
	return c.put(key, b, r, "UPDATE")
}

func (c *Ctx) put(key string, b *model.Base, r record, action string) error {
	if c.written[key] {
		return codes.New(codes.Internal, "%s written twice in one transaction", key)
	}
	if err := ledger.PutJSON(c.stub, key, r); err != nil {
		return err
	}
	c.written[key] = true
	c.changes = append(c.changes, model.Change{Doc: b.Doc, Key: key, Version: b.Version, Action: action})
	return nil
}

// putPrivate writes JSON bytes to a private collection and audits the key
// (never the value).
func (c *Ctx) putPrivate(collection, key string, value []byte) error {
	ck := collection + "/" + key
	if c.written[ck] {
		return codes.New(codes.Internal, "%s written twice in one transaction", ck)
	}
	if err := ledger.PutPrivateRaw(c.stub, collection, key, value); err != nil {
		if errors.Is(err, ledger.ErrNotJSON) {
			return codes.New(codes.BadRequest, "private terms must be JSON")
		}
		return codes.New(codes.PrivateDataUnavailable, "%s: %v", collection, err)
	}
	c.written[ck] = true
	c.changes = append(c.changes, model.Change{Doc: "privateTerms", Key: ck, Action: "PUT_PRIVATE"})
	return nil
}

// checkVersion refuses a write based on a stale screen (T2). A nil
// expectation means the caller did not ask for the check.
func checkVersion(b *model.Base, expected *int64) error {
	if expected != nil && *expected != b.Version {
		return codes.New(codes.StaleVersion, "%s %s is at version %d, you had %d", b.Doc, b.ID, b.Version, *expected)
	}
	return nil
}
