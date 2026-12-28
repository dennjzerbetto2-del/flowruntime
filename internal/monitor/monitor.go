// Package monitor provides an opt-in, protected view of a single runtime replica.
package monitor

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/flowruntime/flowruntime/internal/ir"
)

const (
	DefaultCapacity = 1000
	MaxCapacity     = 5000
	username        = "monitor"
	// PBKDF2-HMAC-SHA256 with 600,000 iterations follows the OWASP
	// password-storage guidance. The salt is unique to this monitor instance.
	passwordIterations = 600_000
	minPasswordBytes   = 12
	maxPasswordBytes   = 1024
	maxAuthConcurrent  = 4
)

//go:embed static/index.html static/monitor.css static/monitor.js
var assets embed.FS

// Monitor holds only a bounded window of requests. It never keeps request bodies,
// response bodies, actual URLs, query strings, headers or expression values.
type Monitor struct {
	passwordSalt [16]byte
	passwordKey  []byte
	authSlots    chan struct{}
	definition   Definition
	definitionMu sync.RWMutex
	editor       ConfigEditor

	mu        sync.Mutex
	entries   []Request
	next      uint64
	active    uint64
	completed uint64
	errors    uint64
}

type Request struct {
	Sequence   uint64    `json:"sequence"`
	RequestID  string    `json:"requestId"`
	Method     string    `json:"method"`
	Route      string    `json:"route"`
	StartedAt  time.Time `json:"startedAt"`
	DurationMS int64     `json:"durationMs"`
	Status     int       `json:"status,omitempty"`
	InFlight   bool      `json:"inFlight"`
}

type Snapshot struct {
	Capacity  int       `json:"capacity"`
	Total     uint64    `json:"total"`
	InFlight  uint64    `json:"inFlight"`
	Completed uint64    `json:"completed"`
	Errors    uint64    `json:"errors"`
	Requests  []Request `json:"requests"`
}

// New prepares a monitor with the compiled, immutable flow structure. It must
// be served on a separate protected listener, not mounted in the workflow router.
func New(program *ir.Program, capacity int, password string) (*Monitor, error) {
	return NewWithSources(program, capacity, password, nil)
}

// NewWithSources optionally displays safe relative names of configuration files.
// Absolute paths or traversal components are omitted, not exposed to the UI.
func NewWithSources(program *ir.Program, capacity int, password string, files []string) (*Monitor, error) {
	if program == nil {
		return nil, fmt.Errorf("monitor requires a compiled program")
	}
	if capacity < 1 || capacity > MaxCapacity {
		return nil, fmt.Errorf("monitor capacity must be between 1 and %d", MaxCapacity)
	}
	if !validPasswordLength(password) || strings.TrimSpace(password) == "" {
		return nil, fmt.Errorf("monitor password must contain between %d and %d bytes and not be blank", minPasswordBytes, maxPasswordBytes)
	}
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, fmt.Errorf("generate monitor password salt: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, password, salt[:], passwordIterations, sha256.Size)
	if err != nil {
		return nil, fmt.Errorf("derive monitor password verifier: %w", err)
	}
	definition := describe(program)
	definition.SourceFiles = safeSources(files)
	return &Monitor{
		passwordSalt: salt,
		passwordKey:  key,
		authSlots:    make(chan struct{}, maxAuthConcurrent),
		definition:   definition,
		entries:      make([]Request, capacity),
	}, nil
}

// Start registers an incoming call and returns a completion function.
// A route must be a configured template or the fixed "unmatched" marker,
// never the actual request path. Old active entries can be evicted to maintain
// the bound; the aggregate in-flight counter still includes them.
func (m *Monitor) Start(requestID, method, route string, started time.Time) func(int) {
	if m == nil {
		return func(int) {}
	}
	m.mu.Lock()
	m.next++
	sequence := m.next
	index := (sequence - 1) % uint64(len(m.entries))
	m.entries[index] = Request{
		Sequence:  sequence,
		RequestID: requestID,
		Method:    safeMethod(method),
		Route:     route,
		StartedAt: started.UTC(),
		InFlight:  true,
	}
	m.active++
	m.mu.Unlock()
	var once sync.Once
	return func(status int) {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.active--
			m.completed++
			if status == 0 || status >= 400 {
				m.errors++
			}
			if m.entries[index].Sequence != sequence {
				return
			}
			entry := &m.entries[index]
			entry.InFlight = false
			entry.Status = status
			entry.DurationMS = time.Since(started).Milliseconds()
		})
	}
}

func safeMethod(method string) string {
	switch strings.ToUpper(method) {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "CONNECT", "TRACE":
		return strings.ToUpper(method)
	default:
		return "OTHER"
	}
}

func (m *Monitor) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := min(uint64(len(m.entries)), m.next)
	out := Snapshot{
		Capacity:  len(m.entries),
		Total:     m.next,
		InFlight:  m.active,
		Completed: m.completed,
		Errors:    m.errors,
		Requests:  make([]Request, 0, count),
	}
	now := time.Now()
	for i := uint64(0); i < count; i++ {
		entry := m.entries[(m.next-1-i)%uint64(len(m.entries))]
		if entry.InFlight {
			entry.DurationMS = max(0, now.Sub(entry.StartedAt).Milliseconds())
		}
		out.Requests = append(out.Requests, entry)
	}
	return out
}

func validPasswordLength(password string) bool {
	return len(password) >= minPasswordBytes && len(password) <= maxPasswordBytes
}

// authenticationStatus limits concurrent expensive password derivations to
// protect the runtime from CPU exhaustion via the separate monitor listener.
func (m *Monitor) authenticationStatus(r *http.Request) int {
	user, password, ok := r.BasicAuth()
	// The username and length policy are public, not secret values.
	if !ok || user != username || !validPasswordLength(password) {
		return http.StatusUnauthorized
	}
	select {
	case m.authSlots <- struct{}{}:
		defer func() { <-m.authSlots }()
	default:
		return http.StatusServiceUnavailable
	}
	key, err := pbkdf2.Key(sha256.New, password, m.passwordSalt[:], passwordIterations, sha256.Size)
	if err != nil || subtle.ConstantTimeCompare(key, m.passwordKey) != 1 {
		return http.StatusUnauthorized
	}
	return http.StatusOK
}

func (m *Monitor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	switch m.authenticationStatus(r) {
	case http.StatusOK:
		// Continue only after successful verification.
	case http.StatusServiceUnavailable:
		http.Error(w, "monitor authentication temporarily busy", http.StatusServiceUnavailable)
		return
	default:
		w.Header().Set("WWW-Authenticate", `Basic realm="FlowRuntime monitor", charset="UTF-8"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if r.URL.Path == "/api/config" || r.URL.Path == "/api/config/reload" {
		m.serveEditor(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/":
		m.asset(w, "static/index.html", "text/html; charset=utf-8")
	case "/monitor.css":
		m.asset(w, "static/monitor.css", "text/css; charset=utf-8")
	case "/monitor.js":
		m.asset(w, "static/monitor.js", "text/javascript; charset=utf-8")
	case "/api/requests":
		writeJSON(w, m.Snapshot())
	case "/api/flows":
		writeJSON(w, m.getDefinition())
	default:
		http.NotFound(w, r)
	}
}

func (m *Monitor) asset(w http.ResponseWriter, path, contentType string) {
	data, err := assets.ReadFile(path)
	if err != nil {
		http.Error(w, "asset unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}
