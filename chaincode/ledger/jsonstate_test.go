package ledger

import (
	"encoding/json"
	"errors"
	"testing"
)

type fakeStub struct{ puts map[string][]byte }

func (f *fakeStub) PutState(k string, v []byte) error { f.puts[k] = v; return nil }
func (f *fakeStub) PutPrivateData(c, k string, v []byte) error {
	f.puts[c+"/"+k] = v
	return nil
}

func TestPutJSONStoresValidJSON(t *testing.T) {
	s := &fakeStub{puts: map[string][]byte{}}
	if err := PutJSON(s, "k", map[string]int64{"amount": 900000}); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(s.puts["k"]) {
		t.Fatalf("stored %q is not JSON", s.puts["k"])
	}
}

func TestPutRawRejectsNonJSON(t *testing.T) {
	s := &fakeStub{puts: map[string][]byte{}}
	err := PutRaw(s, "k", []byte("v1"))
	if !errors.Is(err, ErrNotJSON) {
		t.Fatalf("want ErrNotJSON, got %v", err)
	}
	if _, ok := s.puts["k"]; ok {
		t.Fatal("non-JSON value reached the ledger")
	}
}

func TestPutPrivateJSONRejectsNonJSON(t *testing.T) {
	s := &fakeStub{puts: map[string][]byte{}}
	if err := PutPrivateRaw(s, "c", "k", []byte("rate=11.5%")); !errors.Is(err, ErrNotJSON) {
		t.Fatalf("want ErrNotJSON, got %v", err)
	}
	if err := PutPrivateRaw(s, "c", "k", []byte(`{"rate":"11.5%"}`)); err != nil {
		t.Fatalf("valid JSON rejected: %v", err)
	}
}
