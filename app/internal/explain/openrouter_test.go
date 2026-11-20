package explain

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The request carries the fallback list and no identifying headers; the
// answer reports the model that actually wrote it.
func TestOpenRouterRequest(t *testing.T) {
	var got chatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" || r.Header.Get("HTTP-Referer") != "" || r.Header.Get("X-Title") != "" {
			t.Errorf("headers: %v", r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"model":"b:free","choices":[{"message":{"role":"assistant","content":" - ok "},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	o := NewOpenRouter("k", "a:free, b:free")
	o.url = srv.URL
	text, used, err := o.Write(context.Background(), "sys", "user")
	if err != nil || text != "- ok" || used != "b:free" {
		t.Fatalf("got %q %q %v", text, used, err)
	}
	if got.Model != "a:free" || len(got.Models) != 2 || got.Messages[0].Role != "system" {
		t.Fatalf("request: %+v", got)
	}
	if NewOpenRouter("k", "").Model() != "nvidia/nemotron-3-ultra-550b-a55b:free" {
		t.Fatal("the default is the first free model")
	}
}
