package memledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/ledger"
	"capitaljaal/chaincode/rules"
)

var (
	t0    = time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	bankA = Caller{MSPID: "BankAMSP", Cert: []byte("cert-bank-a"), At: t0}
	bankB = Caller{MSPID: "BankBMSP", Cert: []byte("cert-bank-b"), At: t0}
	trade = Caller{MSPID: "TradeMSP", Cert: []byte("cert-trade"), At: t0}
)

func newLedger() *Ledger {
	return New(map[string][]string{
		"bankATerms": {"BankAMSP", "TradeMSP"},
		"bankBTerms": {"BankBMSP", "TradeMSP"},
	})
}

// claimFrom is a tiny contract: draw amount from the bucket stored at key.
func claimFrom(key string, amount int64) Handler {
	return func(s ledger.Stub) ([]byte, error) {
		var b rules.Bucket
		found, err := ledger.GetJSON(s, key, &b)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, codes.Of(codes.NotFound)
		}
		if err := b.Claim(amount); err != nil {
			return nil, err
		}
		return nil, ledger.PutJSON(s, key, b)
	}
}

func put(key string, v any) Handler {
	return func(s ledger.Stub) ([]byte, error) { return nil, ledger.PutJSON(s, key, v) }
}

func mustSubmit(t *testing.T, l *Ledger, c Caller, h Handler) Outcome {
	t.Helper()
	o, err := l.Submit(c, h, "test")
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func bucketAt(t *testing.T, l *Ledger, key string) rules.Bucket {
	t.Helper()
	var b rules.Bucket
	if err := json.Unmarshal(l.Committed(key), &b); err != nil {
		t.Fatalf("decode %s: %v", key, err)
	}
	return b
}

// B2 at ledger level: two lenders simulate against the same invoice; the
// orderer puts BankA first; BankB's transaction fails its version check;
// BankB's retry, against the new state, is refused by the rule.
func TestRaceOneWinnerThenRuleRefusesRetry(t *testing.T) {
	l := newLedger()
	mustSubmit(t, l, trade, put("inv", rules.Bucket{Capacity: 900_000}))

	txA, oA := l.Simulate(bankA, claimFrom("inv", 600_000), "reserve")
	txB, oB := l.Simulate(bankB, claimFrom("inv", 500_000), "reserve")
	if txA == nil || txB == nil {
		t.Fatalf("both should endorse: %+v %+v", oA.Rejected, oB.Rejected)
	}
	rs, err := l.CommitBlock(txA, txB)
	if err != nil {
		t.Fatal(err)
	}
	if rs[0].Code != "" || rs[1].Code != codes.MVCCReadConflict {
		t.Fatalf("results %+v", rs)
	}
	if got := bucketAt(t, l, "inv"); got.Claimed != 600_000 {
		t.Fatalf("claimed=%d, want only the winner's 600000", got.Claimed)
	}

	retry := mustSubmit(t, l, bankB, claimFrom("inv", 500_000))
	if retry.Code() != codes.InsufficientAvailable || retry.Block != 0 {
		t.Fatalf("retry: %+v", retry)
	}
}

func TestConflictAcrossBlocksToo(t *testing.T) {
	l := newLedger()
	mustSubmit(t, l, trade, put("inv", rules.Bucket{Capacity: 900_000}))
	txB, _ := l.Simulate(bankB, claimFrom("inv", 100_000), "reserve")
	mustSubmit(t, l, bankA, claimFrom("inv", 100_000)) // commits first, in its own block
	r, err := l.Commit(txB)
	if err != nil {
		t.Fatal(err)
	}
	if r.Code != codes.MVCCReadConflict {
		t.Fatalf("stale simulation committed: %+v", r)
	}
}

// Reading an absent key and then creating it must conflict with another
// transaction that created it first (duplicate-invoice guard, B10).
func TestPhantomCreateConflicts(t *testing.T) {
	l := newLedger()
	create := func(s ledger.Stub) ([]byte, error) {
		ok, err := ledger.Exists(s, "fp")
		if err != nil {
			return nil, err
		}
		if ok {
			return nil, codes.Of(codes.DuplicateInvoice)
		}
		return nil, ledger.PutJSON(s, "fp", map[string]string{"by": "x"})
	}
	tx1, _ := l.Simulate(trade, create, "register")
	tx2, _ := l.Simulate(trade, create, "register")
	rs, _ := l.CommitBlock(tx1, tx2)
	if rs[0].Code != "" || rs[1].Code != codes.MVCCReadConflict {
		t.Fatalf("results %+v", rs)
	}
	if o := mustSubmit(t, l, trade, create); o.Code() != codes.DuplicateInvoice {
		t.Fatalf("third register: %+v", o)
	}
}

func TestBlindWritesDoNotConflict(t *testing.T) {
	l := newLedger()
	tx1, _ := l.Simulate(trade, put("a", 1), "w")
	tx2, _ := l.Simulate(trade, put("b", 2), "w")
	rs, _ := l.CommitBlock(tx1, tx2)
	if rs[0].Code != "" || rs[1].Code != "" {
		t.Fatalf("results %+v", rs)
	}
}

func TestNoReadYourOwnWrites(t *testing.T) {
	l := newLedger()
	h := func(s ledger.Stub) ([]byte, error) {
		if err := ledger.PutJSON(s, "k", 1); err != nil {
			return nil, err
		}
		v, _ := s.GetState("k")
		if v != nil {
			return nil, errors.New("saw own write")
		}
		return nil, nil
	}
	if o := mustSubmit(t, l, trade, h); !o.Committed() {
		t.Fatalf("%+v", o)
	}
}

func TestRejectedSimulationWritesNothing(t *testing.T) {
	l := newLedger()
	mustSubmit(t, l, trade, put("inv", rules.Bucket{Capacity: 100}))
	h0 := l.Height()
	o := mustSubmit(t, l, bankA, claimFrom("inv", 101))
	if o.Code() != codes.InsufficientAvailable || o.Committed() {
		t.Fatalf("%+v", o)
	}
	if l.Height() != h0 {
		t.Fatal("a refused proposal was ordered")
	}
}

func TestDelete(t *testing.T) {
	l := newLedger()
	mustSubmit(t, l, trade, put("k", 1))
	mustSubmit(t, l, trade, func(s ledger.Stub) ([]byte, error) { return nil, s.DelState("k") })
	if l.Committed("k") != nil {
		t.Fatal("key survived delete")
	}
}

// Drunix finding 1: one non-JSON value halts the ledger for everyone.
func TestNonJSONHaltsTheLedger(t *testing.T) {
	l := newLedger()
	raw := func(s ledger.Stub) ([]byte, error) { return nil, s.PutState("k", []byte("v1")) }
	if _, err := l.Submit(trade, raw, "bad"); !errors.Is(err, ErrHalted) {
		t.Fatalf("want ErrHalted, got %v", err)
	}
	if _, err := l.Submit(trade, put("k2", 1), "next"); !errors.Is(err, ErrHalted) {
		t.Fatalf("ledger kept going after a halt: %v", err)
	}
}

// ledger.PutRaw refuses the same value at endorsement, so it never halts.
func TestJSONGuardRefusesBeforeOrdering(t *testing.T) {
	l := newLedger()
	o := mustSubmit(t, l, trade, func(s ledger.Stub) ([]byte, error) {
		return nil, ledger.PutRaw(s, "k", []byte("v1"))
	})
	if o.Code() != codes.StateNotJSON || l.Height() != 0 {
		t.Fatalf("%+v height=%d", o, l.Height())
	}
}

// Drunix finding 2: stored JSON comes back re-encoded.
func TestStoredJSONIsReencoded(t *testing.T) {
	l := newLedger()
	in := []byte(`{"rate":"11.5%","a":1}`)
	mustSubmit(t, l, trade, func(s ledger.Stub) ([]byte, error) { return nil, ledger.PutRaw(s, "k", in) })
	out := l.Committed("k")
	if bytes.Equal(in, out) {
		t.Fatal("stored bytes unchanged; tests would miss byte-comparison bugs")
	}
	var a, b map[string]any
	_ = json.Unmarshal(in, &a)
	_ = json.Unmarshal(out, &b)
	if a["rate"] != b["rate"] || a["a"] != b["a"] {
		t.Fatalf("meaning changed: %s", out)
	}
}

func TestPrivateDataMembershipAndHash(t *testing.T) {
	l := newLedger()
	terms := []byte(`{"rate":"11.5%","tenorDays":90}`)
	o := mustSubmit(t, l, bankA, func(s ledger.Stub) ([]byte, error) {
		return nil, ledger.PutPrivateRaw(s, "bankATerms", "t1", terms)
	})
	if !o.Committed() {
		t.Fatalf("%+v", o)
	}

	read := func(c Caller) ([]byte, []byte, error) {
		tx := l.NewTx(c, "read")
		h, _ := tx.GetPrivateDataHash("bankATerms", "t1")
		v, err := tx.GetPrivateData("bankATerms", "t1")
		return v, h, err
	}
	want := sha256.Sum256(terms)
	for _, c := range []Caller{bankA, trade} {
		v, h, err := read(c)
		if err != nil || !bytes.Equal(v, terms) || !bytes.Equal(h, want[:]) {
			t.Fatalf("%s: v=%s err=%v", c.MSPID, v, err)
		}
	}
	v, h, err := read(bankB)
	if err == nil || v != nil {
		t.Fatalf("BankB read BankA's terms: %s", v)
	}
	if !bytes.Equal(h, want[:]) {
		t.Fatal("BankB should still see the hash")
	}

	if o := mustSubmit(t, l, bankB, func(s ledger.Stub) ([]byte, error) {
		return nil, s.PutPrivateData("bankATerms", "t2", []byte(`{}`))
	}); o.Committed() {
		t.Fatal("non-member wrote to the collection")
	}
}

func TestPrivateReadConflicts(t *testing.T) {
	l := newLedger()
	w := func(v string) Handler {
		return func(s ledger.Stub) ([]byte, error) {
			if _, err := s.GetPrivateData("bankATerms", "t"); err != nil {
				return nil, err
			}
			return nil, ledger.PutPrivateRaw(s, "bankATerms", "t", []byte(v))
		}
	}
	tx1, _ := l.Simulate(bankA, w(`{"v":1}`), "w")
	tx2, _ := l.Simulate(bankA, w(`{"v":2}`), "w")
	rs, _ := l.CommitBlock(tx1, tx2)
	if rs[1].Code != codes.MVCCReadConflict {
		t.Fatalf("%+v", rs)
	}
}

func TestOneEventPerTransactionLastWins(t *testing.T) {
	l := newLedger()
	mustSubmit(t, l, trade, func(s ledger.Stub) ([]byte, error) {
		_ = s.SetEvent("first", []byte(`1`))
		_ = s.SetEvent("jaal.audit", []byte(`{"n":2}`))
		return nil, ledger.PutJSON(s, "k", 1)
	})
	ev := l.Events()
	if len(ev) != 1 || ev[0].Name != "jaal.audit" || ev[0].Block != 1 {
		t.Fatalf("events %+v", ev)
	}
}

func TestInvalidTransactionEmitsNoEvent(t *testing.T) {
	l := newLedger()
	mustSubmit(t, l, trade, put("inv", rules.Bucket{Capacity: 10}))
	withEvent := func(s ledger.Stub) ([]byte, error) {
		_ = s.SetEvent("jaal.audit", []byte(`{}`))
		return claimFrom("inv", 1)(s)
	}
	tx1, _ := l.Simulate(bankA, withEvent, "r")
	tx2, _ := l.Simulate(bankB, withEvent, "r")
	_, _ = l.CommitBlock(tx1, tx2)
	if n := len(l.Events()); n != 1 {
		t.Fatalf("%d events; the invalid transaction's event leaked", n)
	}
}

func TestCallerIdentityAndTime(t *testing.T) {
	l := newLedger()
	tx := l.NewTx(bankA, "fn", "a", "b")
	id, err := ledger.Caller(tx)
	if err != nil || id.MSPID != "BankAMSP" || len(id.CertHash) != 64 {
		t.Fatalf("%+v %v", id, err)
	}
	other, _ := ledger.Caller(l.NewTx(bankB, "fn"))
	if other.Key() == id.Key() {
		t.Fatal("different certs share an identity key")
	}
	ts, _ := tx.GetTxTimestamp()
	if !ts.AsTime().Equal(t0) {
		t.Fatalf("timestamp %v", ts.AsTime())
	}
	if fn, args := tx.GetFunctionAndParameters(); fn != "fn" || len(args) != 2 {
		t.Fatalf("%s %v", fn, args)
	}
	if tx.GetTxID() == l.NewTx(bankA, "fn").GetTxID() {
		t.Fatal("transaction IDs repeat")
	}
}

func TestBadCreatorIsUnregistered(t *testing.T) {
	if _, err := ledger.IdentityFromCreator([]byte("junk")); codes.CodeOf(err) != codes.UnregisteredIdentity {
		t.Fatalf("got %v", err)
	}
}

// The invariant holds under real concurrency: many goroutines race to claim
// from one bucket, each simulate-then-commit; the bucket is never overdrawn
// and every unit claimed is accounted for by a committed transaction.
func TestConcurrentClaimsNeverOverdraw(t *testing.T) {
	l := newLedger()
	const capacity, each, workers = 1_000, 7, 64
	mustSubmit(t, l, trade, put("inv", rules.Bucket{Capacity: capacity}))

	var mu sync.Mutex
	committed := 0
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				o, err := l.Submit(bankA, claimFrom("inv", each), "reserve")
				if err != nil {
					t.Error(err)
					return
				}
				if o.Committed() {
					mu.Lock()
					committed++
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	b := bucketAt(t, l, "inv")
	if b.Claimed > capacity || b.Claimed != int64(committed*each) {
		t.Fatalf("claimed=%d committed=%d capacity=%d", b.Claimed, committed, capacity)
	}
}
