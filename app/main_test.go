package main

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"

	"capitaljaal/app/internal/api"
)

func TestHealth(t *testing.T) {
	h := api.New(api.Config{}, nil, nil, nil, UI()).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("status field=%v, want ok", body["status"])
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("no Content-Security-Policy header")
	}
}

// Every file an embedded page or module references must exist in the
// embedded UI, so a broken link fails the build, not the demo.
func TestEmbeddedUIReferencesExist(t *testing.T) {
	ui := UI()
	ref := regexp.MustCompile(`(?:src|href)="([^"#?:]+)"|from\s+['"](\.{1,2}/[^'"]+)['"]|import\(\s*['"](\.{1,2}/[^'"]+)['"]`)
	checked := 0
	err := fs.WalkDir(ui, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".html") || strings.HasSuffix(p, ".js")) {
			return err
		}
		b, err := fs.ReadFile(ui, p)
		if err != nil {
			return err
		}
		for _, m := range ref.FindAllStringSubmatch(string(b), -1) {
			target := m[1] + m[2] + m[3]
			if strings.HasPrefix(target, "/api/") || target == "" {
				continue
			}
			full := path.Clean(path.Join(path.Dir(p), target))
			if strings.HasPrefix(target, "/") {
				full = strings.TrimPrefix(path.Clean(target), "/")
			}
			if full == "" || full == "." {
				continue
			}
			if _, err := fs.Stat(ui, full); err != nil {
				t.Errorf("%s references %s, which is not embedded", p, target)
			}
			checked++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(ui, "index.html"); err != nil {
		t.Fatal("no index.html")
	}
	t.Logf("checked %d references", checked)
}

// The UI must use the plan's wording (L2, L8, L10).
func TestUIWording(t *testing.T) {
	banned := regexp.MustCompile(`(?i)\b(tokens?|tokeni[sz]ed|credit limit|loan offer|settlement)\b`)
	_ = fs.WalkDir(UI(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := fs.ReadFile(UI(), p)
		for i, line := range strings.Split(string(b), "\n") {
			if m := banned.FindString(line); m != "" {
				t.Errorf("%s:%d uses %q", p, i+1, m)
			}
		}
		return nil
	})
}
