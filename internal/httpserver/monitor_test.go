package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/engine"
	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/monitor"
)

type monitorExecutor struct {
	entered chan struct{}
	release chan struct{}
}

func (monitorExecutor) Kind() ir.StepKind { return "monitor-test" }
func (e monitorExecutor) Execute(ctx context.Context, _ *engine.ExecutionContext, _ ir.Step) (expr.StepResult, error) {
	close(e.entered)
	select {
	case <-e.release:
		return expr.StepResult{}, nil
	case <-ctx.Done():
		return expr.StepResult{}, ctx.Err()
	}
}

func TestMonitorThroughWorkflowHandler(t *testing.T) {
	program := &ir.Program{Endpoints: []ir.Endpoint{{
		Method: http.MethodPost, Path: "/products/{id}", Workflow: ir.Workflow{
			Name: "test", Steps: []ir.Step{{ID: "wait", Kind: "monitor-test"}},
			Response: ir.Response{Status: 201, Body: "secret-response"},
		},
	}}}
	e := engine.New(nil, nil)
	executor := monitorExecutor{make(chan struct{}), make(chan struct{})}
	if err := e.Register(executor); err != nil {
		t.Fatal(err)
	}
	m, err := monitor.New(program, 10, "test-monitor-password")
	if err != nil {
		t.Fatal(err)
	}
	s := NewWithMonitor(program, e, nil, m)
	req := httptest.NewRequest(http.MethodPost, "/products/secret-actual-path?secret-query=top", strings.NewReader(`{"anything":"secret-body"}`))
	req.Header.Set("X-Request-ID", "test-r1")
	req.Header.Set("Authorization", "Bearer secret-authorization")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
	defer cancel()
	go func() { s.ServeHTTP(w, req.WithContext(ctx)); close(done) }()
	select {
	case <-executor.entered:
	case <-ctx.Done():
		t.Fatal("workflow not entered")
	}
	view := httptest.NewRequest(http.MethodGet, "/api/requests", nil)
	view.SetBasicAuth("monitor", "test-monitor-password")
	viewResponse := httptest.NewRecorder()
	m.ServeHTTP(viewResponse, view)
	var snap monitor.Snapshot
	if err := json.Unmarshal(viewResponse.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.InFlight != 1 || len(snap.Requests) != 1 || !snap.Requests[0].InFlight ||
		snap.Requests[0].RequestID != "test-r1" || snap.Requests[0].Route != "/products/{id}" ||
		strings.Contains(viewResponse.Body.String(), "secret-") {
		t.Fatalf("bad in-flight data: %s", viewResponse.Body.String())
	}
	close(executor.release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("workflow not completed")
	}
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), "secret-response") {
		t.Fatalf("workflow response changed: %d, %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/health/live", "", 200},
		{http.MethodGet, "/secret-unknown-route", "", 404},
		{http.MethodGet, "/products/secret-id", "", 405},
		{http.MethodPost, "/products/secret-id", "invalid-secret-json", 400},
	} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.status {
			t.Fatalf("%s expected %d, got %d", tc.path, tc.status, w.Code)
		}
	}
	viewResponse = httptest.NewRecorder()
	m.ServeHTTP(viewResponse, view)
	if err := json.Unmarshal(viewResponse.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Total != 4 || snap.Completed != 4 || snap.InFlight != 0 || snap.Errors != 3 || snap.Requests[3].Status != 201 ||
		snap.Requests[2].Route != "unmatched" || snap.Requests[1].Route != "/products/{id}" ||
		strings.Contains(viewResponse.Body.String(), "secret-") {
		t.Fatalf("bad final data: %s", viewResponse.Body.String())
	}
}
