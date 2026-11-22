// Package offledger is everything that must never be on the shared ledger:
// legal names and identifiers, invoice documents, payment-rail references,
// and the log of rejected attempts (B14, B15, L6).
//
// The ledger carries only keyed fingerprints (HMAC-SHA256 under a key held
// here) and SHA-256 digests. Erasing a subject deletes its record here; the
// fingerprints on the ledger then lead nowhere, which is how an append-only
// ledger coexists with the right to erasure.
//
// Storage is a JSON file plus one file per document under a data directory.
// It is per deployment, demo-grade, and documented as such.
package offledger

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Subject is personal or identifying data behind a fingerprint.
type Subject struct {
	Ref    string            `json:"ref"` // the fingerprint on the ledger
	Kind   string            `json:"kind"`
	Fields map[string]string `json:"fields"`
	At     string            `json:"at"`
}

// Rejection is one refused or invalid attempt (B15): the ledger only records
// what committed, so the API keeps the rest.
type Rejection struct {
	At      string `json:"at"`
	WS      string `json:"ws"`
	Actor   string `json:"actor"`
	Fn      string `json:"fn"`
	Outcome string `json:"outcome"`
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
	TxID    string `json:"txId,omitempty"`
	// ReceivableID is the invoice the refused request named, if any, so
	// early warnings can count refusals per MSME.
	ReceivableID string `json:"receivableId,omitempty"`
}

// Workspace is one visitor's sandbox on the shared ledger.
type Workspace struct {
	ID      string `json:"id"`
	Created string `json:"created"`
	Status  string `json:"status"` // SEEDING, READY, FAILED
	Error   string `json:"error,omitempty"`
}

type file struct {
	Subjects   map[string]Subject   `json:"subjects"`
	Rejections []Rejection          `json:"rejections"`
	Workspaces map[string]Workspace `json:"workspaces"`
}

// Store is the off-ledger store.
type Store struct {
	dir string
	key []byte

	mu sync.Mutex
	f  file
}

const maxRejections = 5000

// Open opens (or creates) the store in dir. The fingerprint key is created
// once and kept in dir; losing it makes every fingerprint unlinkable.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o700); err != nil {
		return nil, err
	}
	kp := filepath.Join(dir, "fingerprint.key")
	key, err := os.ReadFile(kp)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.WriteFile(kp, key, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, key: key, f: file{Subjects: map[string]Subject{}, Workspaces: map[string]Workspace{}}}
	b, err := os.ReadFile(filepath.Join(dir, "store.json"))
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &s.f); err != nil {
			return nil, fmt.Errorf("store.json: %w", err)
		}
		if s.f.Subjects == nil {
			s.f.Subjects = map[string]Subject{}
		}
		if s.f.Workspaces == nil {
			s.f.Workspaces = map[string]Workspace{}
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	return s, nil
}

// Fingerprint is the keyed hash of parts, joined unambiguously.
func (s *Store) Fingerprint(parts ...string) string {
	m := hmac.New(sha256.New, s.key)
	for _, p := range parts {
		fmt.Fprintf(m, "%d:%s;", len(p), p)
	}
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Store) saveLocked() error {
	b, err := json.Marshal(s.f)
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, "store.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir, "store.json"))
}

// PutSubject stores identifying fields and returns their fingerprint, which
// is what goes on the ledger.
func (s *Store) PutSubject(kind string, fields map[string]string, keyParts ...string) (string, error) {
	ref := s.Fingerprint(append([]string{kind}, keyParts...)...)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.f.Subjects[ref] = Subject{Ref: ref, Kind: kind, Fields: fields, At: time.Now().UTC().Format(time.RFC3339)}
	return ref, s.saveLocked()
}

// Subject resolves a fingerprint, if the subject has not been erased.
func (s *Store) Subject(ref string) (Subject, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.f.Subjects[ref]
	return x, ok
}

// Erase deletes a subject (DPDP erasure). The fingerprint stays on the
// ledger and no longer resolves to anything.
func (s *Store) Erase(ref string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.f.Subjects[ref]; !ok {
		return false, nil
	}
	delete(s.f.Subjects, ref)
	return true, s.saveLocked()
}

var digestShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// PutDocument stores a document and returns its SHA-256 digest, which is
// what goes on the ledger (B14).
func (s *Store) PutDocument(content []byte) (string, error) {
	h := sha256.Sum256(content)
	d := hex.EncodeToString(h[:])
	p := filepath.Join(s.dir, "docs", d)
	if _, err := os.Stat(p); err == nil {
		return d, nil
	}
	return d, os.WriteFile(p, content, 0o600)
}

// Document returns a document by digest, re-checking the digest.
func (s *Store) Document(digest string) ([]byte, error) {
	if !digestShape.MatchString(digest) {
		return nil, errors.New("not a digest")
	}
	b, err := os.ReadFile(filepath.Join(s.dir, "docs", digest))
	if err != nil {
		return nil, err
	}
	if h := sha256.Sum256(b); hex.EncodeToString(h[:]) != digest {
		return nil, errors.New("document does not match its digest")
	}
	return b, nil
}

// LogRejection records a refused or invalid attempt.
func (s *Store) LogRejection(r Rejection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.At == "" {
		r.At = time.Now().UTC().Format(time.RFC3339)
	}
	s.f.Rejections = append(s.f.Rejections, r)
	if n := len(s.f.Rejections); n > maxRejections {
		s.f.Rejections = append([]Rejection(nil), s.f.Rejections[n-maxRejections:]...)
	}
	_ = s.saveLocked() // the log is best-effort; a write failure must not fail the request
}

// Rejections lists a workspace's rejected attempts, newest first.
func (s *Store) Rejections(ws string, limit int) []Rejection {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Rejection{} // never nil: an empty list must encode as [], not null
	for i := len(s.f.Rejections) - 1; i >= 0 && len(out) < limit; i-- {
		if r := s.f.Rejections[i]; r.WS == ws {
			out = append(out, r)
		}
	}
	return out
}

// PutWorkspace records a workspace's state.
func (s *Store) PutWorkspace(w Workspace) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w.Created == "" {
		if old, ok := s.f.Workspaces[w.ID]; ok {
			w.Created = old.Created
		} else {
			w.Created = time.Now().UTC().Format(time.RFC3339)
		}
	}
	s.f.Workspaces[w.ID] = w
	return s.saveLocked()
}

// Workspace looks a workspace up.
func (s *Store) Workspace(id string) (Workspace, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.f.Workspaces[id]
	return w, ok
}

// ---------------------------------------------------------------------------
// Payment evidence sources (D9)
//
// Each rail Capital Jaal would take payment evidence from sits behind one
// interface. In the prototype every source is simulated: it issues a
// reference in the rail's shape, marked as simulated. A pilot replaces a
// stub with an adapter that reads the bank's own confirmation.

// Source issues a reference for a payment on its rail.
type Source interface {
	Name() string
	NewReference() string
}

type sim struct {
	name, prefix string
	n            int
}

func (x sim) Name() string { return x.name }

func (x sim) NewReference() string {
	b := make([]byte, x.n)
	_, _ = rand.Read(b)
	return x.prefix + strings.ToUpper(hex.EncodeToString(b))
}

type uetr struct{}

func (uetr) Name() string { return "CROSS_BORDER_UETR" }

// NewReference is a random UUID v4, the shape of a UETR.
func (uetr) NewReference() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Sources is every simulated source, by EvidenceSource name.
var Sources = map[string]Source{
	"DOMESTIC_TRANSFER":  sim{"DOMESTIC_TRANSFER", "SIMUTR", 8},
	"MANDATE_DEBIT":      sim{"MANDATE_DEBIT", "SIMMND", 8},
	"CROSS_BORDER_UETR":  uetr{},
	"EXPORT_REALISATION": sim{"EXPORT_REALISATION", "SIMERC", 7},
}

// PutReference stores a rail reference and returns its keyed hash for the
// ledger.
func (s *Store) PutReference(source, ref string) (string, error) {
	return s.PutSubject("paymentRef", map[string]string{"source": source, "reference": ref}, source, ref)
}
