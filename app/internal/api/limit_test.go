package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The write limit holds one minute's allowance per address, refills over
// time, and keeps addresses apart.
func TestSpend(t *testing.T) {
	s := New(Config{WritesPerMinute: 3}, nil, nil, nil, nil)
	now := time.Now()
	for i := 0; i < 3; i++ {
		if wait := s.spend("a", now); wait != 0 {
			t.Fatalf("write %d refused", i+1)
		}
	}
	wait := s.spend("a", now)
	if wait <= 0 || wait > 20*time.Second {
		t.Fatalf("fourth write: wait %v, want up to 20s", wait)
	}
	if s.spend("b", now) != 0 {
		t.Fatal("another address was limited")
	}
	if s.spend("a", now.Add(21*time.Second)) != 0 {
		t.Fatal("allowance did not refill")
	}
	if s.spend("a", now.Add(time.Hour)) != 0 || s.spend("a", now.Add(time.Hour)) != 0 || s.spend("a", now.Add(time.Hour)) != 0 {
		t.Fatal("a full allowance was not restored")
	}
	if s.spend("a", now.Add(time.Hour)) == 0 {
		t.Fatal("allowance grew beyond one minute's worth")
	}
}

// Only public POST requests (those that came through the reverse proxy) are
// limited; reads and the operator's direct requests never are.
func TestLimitWrites(t *testing.T) {
	s := New(Config{WritesPerMinute: 1}, nil, nil, nil, nil)
	h := s.limitWrites(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	do := func(method, forwarded string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/tx/X", nil)
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if c := do("POST", "203.0.113.7").Code; c != http.StatusNoContent {
		t.Fatalf("first public write: %d", c)
	}
	w := do("POST", "203.0.113.7")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("second public write: %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	for i := 0; i < 5; i++ {
		if c := do("GET", "203.0.113.7").Code; c != http.StatusNoContent {
			t.Fatalf("read limited: %d", c)
		}
		if c := do("POST", "").Code; c != http.StatusNoContent {
			t.Fatalf("operator write limited: %d", c)
		}
	}

	off := New(Config{}, nil, nil, nil, nil)
	h = off.limitWrites(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for i := 0; i < 5; i++ {
		if c := do("POST", "203.0.113.7").Code; c != http.StatusNoContent {
			t.Fatalf("limit applied while switched off: %d", c)
		}
	}
}
