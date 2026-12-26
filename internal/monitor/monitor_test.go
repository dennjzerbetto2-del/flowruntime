package monitor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/ir"
)

const testPassword = "secret-monitor-test"

func TestMonitorAuthenticationAndRedactedDefinition(t *testing.T) {
	program := &ir.Program{
		Service: "test", Version: "1",
		Address: "DO_NOT_LEAK_ADDRESS",
		Dependencies: map[string]ir.Dependency{"catalog": {
			BaseURL: "https://DO_NOT_LEAK_URL",
			Auth:    &ir.OAuth2Config{TokenURL: "https://DO_NOT_LEAK_TOKEN", ClientSecretEnv: "DO_NOT_LEAK_TOKEN_ENV"},
			TLS:     &ir.TLSConfig{KeyFile: "DO_NOT_LEAK_KEY_FILE"},
		}},
		Endpoints: []ir.Endpoint{{Method: "GET", Path: "/products/{id}", Workflow: ir.Workflow{
			Name: "products", Response: ir.Response{Status: 200, Body: "DO_NOT_LEAK_RESPONSE"},
			Steps: []ir.Step{{
				ID: "fanout", Kind: ir.StepParallel, Parallel: &ir.Parallel{
					MaxConcurrency: 2,
					Steps: []ir.Step{{
						ID: "call", Kind: ir.StepCall,
						When: &ir.Condition{Source: "DO_NOT_LEAK_CONDITION"},
						Call: &ir.Call{Method: "GET", Dependency: "catalog", Path: "DO_NOT_LEAK_PATH", Query: "DO_NOT_LEAK_QUERY", Headers: "DO_NOT_LEAK_HEADER", Body: "DO_NOT_LEAK_BODY", IdempotencyKey: "DO_NOT_LEAK_IDEMPOTENCY"},
					}, {ID: "script", Kind: ir.StepScript, Script: &ir.Script{File: "DO_NOT_LEAK_FILE", Input: "DO_NOT_LEAK_INPUT"}}},
				},
			}, {ID: "transform", Kind: ir.StepTransform, Transform: &ir.Transform{Value: "DO_NOT_LEAK_TRANSFORM"}}},
		}}},
	}
	m, err := New(program, 3, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/monitor.js", "/monitor.css", "/api/flows", "/api/requests", "/missing"} {
		for _, user := range []string{"", "wrong", "monitor"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			if user != "" {
				req.SetBasicAuth(user, "invalid-password")
			}
			w := httptest.NewRecorder()
			m.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
				t.Fatalf("%s without credentials: %d", path, w.Code)
			}
			if strings.Contains(w.Body.String(), "DO_NOT_LEAK") {
				t.Fatal("unauthenticated data exposed")
			}
		}
	}
	for _, path := range []string{"/", "/monitor.js", "/monitor.css", "/api/flows", "/api/requests"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("monitor", testPassword)
		w := httptest.NewRecorder()
		m.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("%s authorized: %d, headers=%v", path, w.Code, w.Header())
		}
		if strings.Contains(w.Body.String(), "DO_NOT_LEAK") || strings.Contains(w.Body.String(), testPassword) {
			t.Fatalf("%s exposed hidden fields", path)
		}
		if path == "/api/flows" {
			var def Definition
			if err := json.Unmarshal(w.Body.Bytes(), &def); err != nil {
				t.Fatal(err)
			}
			if def.Service != "test" || len(def.Flows) != 1 || def.Flows[0].Route != "/products/{id}" ||
				len(def.Flows[0].Steps) != 2 || def.Flows[0].Steps[0].Steps[0].Dependency != "catalog" ||
				!def.Flows[0].Steps[0].Steps[0].Conditional || !def.Dependencies[0].OAuth2 || !def.Dependencies[0].TLS {
				t.Fatalf("definition not represented: %+v", def)
			}
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/requests", nil)
	req.SetBasicAuth("monitor", testPassword)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("mutation accepted: %d", w.Code)
	}
}

func TestMonitorBoundedWindowAndLiveCounts(t *testing.T) {
	m, err := New(&ir.Program{}, 2, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Second)
	finish1 := m.Start("r1", "GET", "/test", start)
	finish2 := m.Start("r2", "CUSTOM-SENSITIVE", "unmatched", start)
	finish3 := m.Start("r3", "POST", "/test", start)
	snapshot := m.Snapshot()
	if len(snapshot.Requests) != 2 || snapshot.Total != 3 || snapshot.InFlight != 3 ||
		snapshot.Requests[0].RequestID != "r3" || snapshot.Requests[1].Method != "OTHER" ||
		!snapshot.Requests[0].InFlight || snapshot.Requests[0].DurationMS < 1000 {
		t.Fatalf("bad initial snapshot: %+v", snapshot)
	}
	finish1(404)
	finish1(404) // A callback can't decrement counters twice.
	finish2(503)
	finish3(200)
	snapshot = m.Snapshot()
	if snapshot.Completed != 3 || snapshot.InFlight != 0 || snapshot.Errors != 2 ||
		snapshot.Requests[0].Status != 200 || snapshot.Requests[1].Status != 503 || snapshot.Requests[1].InFlight {
		t.Fatalf("bad final snapshot: %+v", snapshot)
	}
}

func TestMonitorConcurrentRecording(t *testing.T) {
	m, err := New(&ir.Program{}, 5, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			finish := m.Start("same-request-id", "GET", "/test", time.Now())
			_ = m.Snapshot()
			finish(200)
		}()
	}
	wg.Wait()
	snapshot := m.Snapshot()
	if snapshot.Total != 100 || snapshot.Completed != 100 || snapshot.InFlight != 0 || snapshot.Errors != 0 || len(snapshot.Requests) != 5 {
		t.Fatalf("bad concurrent snapshot: %+v", snapshot)
	}
}

func TestMonitorInvalidConfig(t *testing.T) {
	for _, tc := range []struct {
		capacity int
		password string
	}{{0, testPassword}, {MaxCapacity + 1, testPassword}, {1, ""}, {1, "12345678901"}, {1, "            "}, {1, strings.Repeat("x", maxPasswordBytes+1)}} {
		if _, err := New(&ir.Program{}, tc.capacity, tc.password); err == nil {
			t.Fatalf("invalid config accepted: %+v", tc)
		}
	}
	if _, err := New(nil, 1, testPassword); err == nil {
		t.Fatal("nil program accepted")
	}
}

func TestMonitorOnlyDisplaysSafeRelativeSourceNames(t *testing.T) {
	m, err := NewWithSources(&ir.Program{}, 1, testPassword, []string{
		"main.yaml", "./flows/a.yaml", "flows/a.yaml", "/secret/private.yaml",
		"flows/../../secret/private.yaml", "C:\\secret\\private.yaml", "file\nname",
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/flows", nil)
	req.SetBasicAuth("monitor", testPassword)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, req)
	var def Definition
	if err := json.Unmarshal(w.Body.Bytes(), &def); err != nil {
		t.Fatal(err)
	}
	if strings.Join(def.SourceFiles, ",") != "main.yaml,flows/a.yaml" {
		t.Fatalf("unexpected file names: %v", def.SourceFiles)
	}
}

func TestMonitorPasswordVerifierUsesRandomSalt(t *testing.T) {
	a, err := New(&ir.Program{}, 1, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(&ir.Program{}, 1, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if a.passwordSalt == b.passwordSalt || string(a.passwordKey) == string(b.passwordKey) {
		t.Fatal("two monitor instances must not have identical password verifiers")
	}
	for _, m := range []*Monitor{a, b} {
		for _, tc := range []struct {
			user, password string
			want           int
		}{
			{"monitor", testPassword, http.StatusOK},
			{"wrong", testPassword, http.StatusUnauthorized},
			{"monitor", testPassword + "x", http.StatusUnauthorized},
			{"monitor", strings.Repeat("x", maxPasswordBytes+1), http.StatusUnauthorized},
		} {
			r := httptest.NewRequest(http.MethodGet, "/api/flows", nil)
			r.SetBasicAuth(tc.user, tc.password)
			w := httptest.NewRecorder()
			m.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("want status %d, got %d", tc.want, w.Code)
			}
		}
	}
}

func TestMonitorAuthenticationSaturationFailsClosed(t *testing.T) {
	m, err := New(&ir.Program{}, 1, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/requests", nil)
	r.SetBasicAuth("monitor", testPassword)
	for i := 0; i < cap(m.authSlots); i++ {
		m.authSlots <- struct{}{}
	}
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "requests") {
		t.Fatalf("monitor did not fail closed: %d", w.Code)
	}
	for i := 0; i < cap(m.authSlots); i++ {
		<-m.authSlots
	}
	w = httptest.NewRecorder()
	m.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("monitor did not recover: %d", w.Code)
	}
	if len(m.authSlots) != 0 {
		t.Fatal("authentication slot leaked")
	}
}
