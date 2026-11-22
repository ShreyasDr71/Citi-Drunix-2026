// Package api is the Capital Jaal HTTP API: one process, one gateway
// connection per organisation, every simulated participant signing with its
// own org's identity (D11).
//
// Writes go through the Drunix network and come back with one of four
// outcomes (E14). Reads are SQL on the viewing organisation's own
// YugabyteDB, so only committed data is shown (T4), filtered to what that
// participant needs to know (L1, L11).
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"capitaljaal/app/internal/cast"
	"capitaljaal/app/internal/explain"
	"capitaljaal/app/internal/fabric"
	"capitaljaal/app/internal/offledger"
	"capitaljaal/app/internal/state"
)

// Ledger is the write side: the Drunix gateways.
type Ledger interface {
	Do(ctx context.Context, s fabric.Signer, ws, fn string, req any, transient map[string][]byte) fabric.Result
	Endorse(ctx context.Context, s fabric.Signer, ws, fn string, req any, transient map[string][]byte) *fabric.Pending
	Submit(ctx context.Context, p *fabric.Pending) fabric.Result
	Evaluate(ctx context.Context, s fabric.Signer, fn string, req any) (json.RawMessage, error)
	IdentityBytes(s fabric.Signer) ([]byte, error)
}

// Config is the server's configuration.
type Config struct {
	// Orderers are host:port addresses probed by the network page.
	Orderers []string
	// Peers maps MSP ID to its Lite Peer and Committing Peer addresses.
	Peers map[string][]string
	// MaxWorkspacesPerHour limits new workspaces per client address.
	MaxWorkspacesPerHour int
	// WritesPerMinute limits POST requests per client address that arrive
	// through the reverse proxy (public traffic). Zero means no limit.
	// Requests made straight to the app's port, which is published on
	// loopback only, are the operator's and are never limited.
	WritesPerMinute int
	// AI writes advisory explanations (refusals, summaries). Nil means the
	// feature is off and the UI hides it.
	AI *explain.Service
}

// Server is the API.
type Server struct {
	cfg Config
	led Ledger
	db  *state.DB
	off *offledger.Store
	ui  fs.FS

	seedSlots chan struct{}

	mu      sync.Mutex
	seeding map[string]*progress
	limits  map[string][]time.Time
	wsLocks map[string]*sync.Mutex
	buckets map[string]*bucket
	// demos is each workspace's set-up Demo Mode scenarios (in memory).
	demos map[string]map[string]*demoInfo
}

// bucket is one client address's write allowance (a token bucket).
type bucket struct {
	tokens float64
	seen   time.Time
}

// New builds the server. ui may be nil (API only).
func New(cfg Config, led Ledger, db *state.DB, off *offledger.Store, ui fs.FS) *Server {
	if cfg.MaxWorkspacesPerHour == 0 {
		cfg.MaxWorkspacesPerHour = 30
	}
	return &Server{cfg: cfg, led: led, db: db, off: off, ui: ui,
		seedSlots: make(chan struct{}, 3),
		seeding:   map[string]*progress{}, limits: map[string][]time.Time{}, wsLocks: map[string]*sync.Mutex{},
		buckets: map[string]*bucket{}, demos: map[string]map[string]*demoInfo{}}
}

// Handler is every route.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/health", s.health)
	m.HandleFunc("GET /api/cast", s.castList)
	m.HandleFunc("GET /api/codes", s.codeList)
	m.HandleFunc("GET /api/session", s.session)
	m.HandleFunc("POST /api/session", s.newSession)
	m.HandleFunc("POST /api/tx/{fn}", s.tx)
	m.HandleFunc("POST /api/query/{fn}", s.query)
	m.HandleFunc("POST /api/race", s.race)
	m.HandleFunc("GET /api/snapshot", s.snapshot)
	m.HandleFunc("GET /api/estimate", s.estimate)
	m.HandleFunc("GET /api/insight", s.insight)
	m.HandleFunc("POST /api/charge", s.charge)
	m.HandleFunc("GET /api/pay/{receivable}", s.payInstruction)
	m.HandleFunc("GET /api/audit", s.audit)
	m.HandleFunc("GET /api/rejections", s.rejections)
	m.HandleFunc("GET /api/network", s.network)
	m.HandleFunc("GET /api/terms/{claim}", s.termsView)
	m.HandleFunc("GET /api/document/{digest}", s.document)
	m.HandleFunc("GET /api/subject/{ref}", s.subject)
	m.HandleFunc("POST /api/erase/{ref}", s.erase)
	m.HandleFunc("GET /api/demo", s.demoList)
	m.HandleFunc("POST /api/demo/{id}", s.demo)
	m.HandleFunc("GET /api/ai", s.aiStatus)
	m.HandleFunc("POST /api/ai/refusal", s.explainRefusal)
	m.HandleFunc("POST /api/ai/summary", s.explainSummary)
	if s.ui != nil {
		files := http.FileServerFS(s.ui)
		m.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			files.ServeHTTP(w, r)
		}))
	}
	return secure(s.limitWrites(m))
}

// limitWrites applies the per-address write limit to public POST requests:
// the allowance refills at WritesPerMinute and holds at most one minute's
// worth. A refused request gets 429 and a Retry-After header.
func (s *Server) limitWrites(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.WritesPerMinute > 0 && r.Method == http.MethodPost && r.Header.Get("X-Forwarded-For") != "" {
			if wait := s.spend(clientAddr(r), time.Now()); wait > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
				fail(w, http.StatusTooManyRequests, "RATE_LIMITED", "too many writes from this address; try again shortly")
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

// spend takes one write from addr's allowance. It returns zero if the write
// may proceed, or how long until the next one may.
func (s *Server) spend(addr string, now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := float64(s.cfg.WritesPerMinute)
	if len(s.buckets) > 10000 { // forget idle addresses
		for a, b := range s.buckets {
			if now.Sub(b.seen) > time.Minute {
				delete(s.buckets, a)
			}
		}
	}
	b, ok := s.buckets[addr]
	if !ok {
		b = &bucket{tokens: limit, seen: now}
		s.buckets[addr] = b
	}
	b.tokens = min(limit, b.tokens+now.Sub(b.seen).Minutes()*limit)
	b.seen = now
	if b.tokens < 1 {
		return time.Duration((1 - b.tokens) / limit * float64(time.Minute))
	}
	b.tokens--
	return 0
}

// secure adds security headers and a body limit to every response.
func secure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		h.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------------------
// helpers

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiError{Error: msg, Code: code})
}

func readJSON(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.UseNumber()
	if err := d.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func newID(prefix string, n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

const wsCookie = "jaal_ws"

// workspace resolves the caller's workspace from its cookie (or the
// X-Jaal-Workspace header, for scripts) and requires it to be ready.
func (s *Server) workspace(w http.ResponseWriter, r *http.Request) (string, bool) {
	ws := r.Header.Get("X-Jaal-Workspace")
	if ws == "" {
		if c, err := r.Cookie(wsCookie); err == nil {
			ws = c.Value
		}
	}
	if ws == "" {
		fail(w, http.StatusUnauthorized, "NO_WORKSPACE", "start a session first (POST /api/session)")
		return "", false
	}
	rec, ok := s.off.Workspace(ws)
	if !ok {
		fail(w, http.StatusUnauthorized, "NO_WORKSPACE", "unknown workspace; start a new session")
		return "", false
	}
	if rec.Status != wsReady {
		fail(w, http.StatusConflict, "WORKSPACE_NOT_READY", "workspace is "+strings.ToLower(rec.Status))
		return "", false
	}
	return ws, true
}

// member resolves the acting participant named by ?as= or the body.
func member(w http.ResponseWriter, id string) (cast.Member, bool) {
	m, ok := cast.Get(id)
	if !ok {
		fail(w, http.StatusBadRequest, "UNKNOWN_PARTICIPANT", "choose a participant: "+strings.Join(cast.IDs(), ", "))
		return cast.Member{}, false
	}
	return m, true
}

// lock serialises a workspace's scripted sequences (seeding, demo setup), so two
// tabs cannot interleave them.
func (s *Server) lock(ws string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.wsLocks[ws]
	if !ok {
		l = &sync.Mutex{}
		s.wsLocks[ws] = l
	}
	return l
}

func clientAddr(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// allow applies the per-address workspace limit.
func (s *Server) allow(addr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := time.Now().Add(-time.Hour)
	var keep []time.Time
	for _, t := range s.limits[addr] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	if len(keep) >= s.cfg.MaxWorkspacesPerHour {
		s.limits[addr] = keep
		return false
	}
	s.limits[addr] = append(keep, time.Now())
	return true
}

// ---------------------------------------------------------------------------
// basic routes

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"status": "ok"}
	if s.db != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		dbs := map[string]string{}
		for msp, err := range s.db.Ping(ctx) {
			if err != nil {
				dbs[msp] = "down"
				out["status"] = "degraded"
			} else {
				dbs[msp] = "up"
			}
		}
		out["stateDatabases"] = dbs
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) castList(w http.ResponseWriter, _ *http.Request) {
	type org struct {
		MSP  string `json:"msp"`
		Name string `json:"name"`
	}
	orgs := make([]org, 0, len(cast.Orgs))
	for _, o := range cast.Orgs {
		orgs = append(orgs, org{o, cast.OrgName(o)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": cast.All, "orgs": orgs})
}

func logf(format string, args ...any) { log.Printf(format, args...) }
