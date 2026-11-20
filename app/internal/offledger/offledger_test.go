package offledger

import (
	"encoding/json"
	"testing"
)

// A workspace with no refused attempts lists [], not null: the Audit trail
// page counts the entries.
func TestRejectionsEmptyIsAList(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(s.Rejections("ws-none", 50))
	if string(b) != "[]" {
		t.Fatalf("got %s", b)
	}
}
