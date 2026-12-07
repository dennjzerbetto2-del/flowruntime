package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/engine"
	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/observability"
)

func TestRESTRouteAndRequestID(t *testing.T) {
	program := &ir.Program{Endpoints: []ir.Endpoint{{Method: "POST", Path: "/hello/{name}", Workflow: ir.Workflow{Response: ir.Response{Status: 200, Body: map[string]any{"greeting": "hello ${request.path.name}"}}}}}}
	s := New(program, engine.New(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/hello/Ada", strings.NewReader(`{}`))
	req.Header.Set("X-Request-ID", "test-123")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Request-ID") != "test-123" {
		t.Fatal("request id not propagated")
	}
	if !strings.Contains(w.Body.String(), "hello Ada") {
		t.Fatalf("body=%s", w.Body.String())
	}
}
func TestNotFound(t *testing.T) {
	s := New(&ir.Program{}, engine.New(nil, nil))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/missing", nil))
	if w.Code != 404 {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestParallelTimeoutMapsToGatewayTimeout(t *testing.T) {
	program := &ir.Program{Endpoints: []ir.Endpoint{{Method: http.MethodGet, Path: "/timeout", Workflow: ir.Workflow{Steps: []ir.Step{{ID: "fanout", Kind: ir.StepParallel, Parallel: &ir.Parallel{Timeout: 1, Steps: []ir.Step{{ID: "unused", Kind: "missing"}}}}}}}}}
	// A minimal custom IR workflow is used to verify the HTTP error mapping.
	e := engine.New(nil, nil)
	if err := e.Register(timeoutTestExecutor{}); err != nil {
		t.Fatal(err)
	}
	program.Endpoints[0].Workflow.Steps[0].Parallel.Steps[0].Kind = "timeout-test"
	s := New(program, e)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/timeout", nil))
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

type timeoutTestExecutor struct{}

func (timeoutTestExecutor) Kind() ir.StepKind { return "timeout-test" }
func (timeoutTestExecutor) Execute(ctx context.Context, _ *engine.ExecutionContext, _ ir.Step) (expr.StepResult, error) {
	<-ctx.Done()
	return expr.StepResult{}, ctx.Err()
}

func TestCircuitOpenMapsToServiceUnavailable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	dependencies := map[string]ir.Dependency{"inventory": {
		BaseURL:        upstream.URL,
		CircuitBreaker: &ir.CircuitBreakerPolicy{FailureThreshold: 1, OpenDuration: time.Minute, HalfOpenMaxCalls: 1},
	}}
	workflow := ir.Workflow{Steps: []ir.Step{{ID: "inventory", Kind: ir.StepCall, Call: &ir.Call{Dependency: "inventory", Method: http.MethodGet, Path: "/items"}}}}
	program := &ir.Program{Dependencies: dependencies, Endpoints: []ir.Endpoint{{Method: http.MethodGet, Path: "/items", Workflow: workflow}}}
	s := New(program, engine.New(dependencies, nil))

	first := httptest.NewRecorder()
	s.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/items", nil))
	if first.Code != http.StatusBadGateway {
		t.Fatalf("first upstream failure status=%d, want 502", first.Code)
	}
	second := httptest.NewRecorder()
	s.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/items", nil))
	if second.Code != http.StatusServiceUnavailable {
		t.Fatalf("open circuit status=%d, want 503 body=%s", second.Code, second.Body.String())
	}
}

func TestMissingConfiguredIdempotencyKeyMapsToBadRequest(t *testing.T) {
	dependencies := map[string]ir.Dependency{"payment": {BaseURL: "http://payment.local"}}
	workflow := ir.Workflow{Steps: []ir.Step{{ID: "payment", Kind: ir.StepCall, Call: &ir.Call{
		Dependency: "payment", Method: http.MethodPost, Path: "/payments", IdempotencyKey: "${request.header.Idempotency-Key}",
	}}}}
	program := &ir.Program{Dependencies: dependencies, Endpoints: []ir.Endpoint{{Method: http.MethodPost, Path: "/payments", Workflow: workflow}}}
	s := New(program, engine.New(dependencies, nil))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/payments", strings.NewReader(`{}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing idempotency key status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestHealthReadinessAndMetricsEndpoints(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("FLOW_TRACE_SAMPLE_RATIO", "0")
	t.Setenv("FLOW_HISTORY_ENDPOINT_ENABLED", "false")
	t.Setenv("FLOW_HISTORY_CAPACITY", "500")
	obs, err := observability.New(context.Background(), "test-service", "test-version")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := obs.Shutdown(ctx); err != nil {
			t.Errorf("shutdown observability: %v", err)
		}
	}()
	s := NewWithObservability(&ir.Program{}, engine.New(nil, nil), obs)

	ready := httptest.NewRecorder()
	s.ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if ready.Code != http.StatusServiceUnavailable {
		t.Fatalf("initial readiness status=%d, want 503", ready.Code)
	}
	live := httptest.NewRecorder()
	s.ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/health/live", nil))
	if live.Code != http.StatusOK {
		t.Fatalf("liveness status=%d, want 200", live.Code)
	}

	obs.SetReady(true)
	ready = httptest.NewRecorder()
	s.ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if ready.Code != http.StatusOK {
		t.Fatalf("ready status=%d, want 200", ready.Code)
	}

	missing := httptest.NewRecorder()
	s.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/not-found", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing route status=%d, want 404", missing.Code)
	}
	metrics := httptest.NewRecorder()
	s.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if metrics.Code != http.StatusOK || !strings.Contains(metrics.Body.String(), "flow_http_requests_total") {
		t.Fatalf("metrics endpoint did not expose runtime metrics: status=%d body=%s", metrics.Code, metrics.Body.String())
	}
}

func TestInvalidRequestIDIsReplaced(t *testing.T) {
	s := New(&ir.Program{}, engine.New(nil, nil))
	req := httptest.NewRequest(http.MethodGet, "/missing", nil)
	req.Header.Set("X-Request-ID", "bad request id")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	got := w.Header().Get("X-Request-ID")
	if got == "bad request id" || !strings.HasPrefix(got, "flow-") {
		t.Fatalf("unsafe request ID was not replaced: %q", got)
	}
}

func TestOptionalExecutionHistoryEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("FLOW_TRACE_SAMPLE_RATIO", "0")
	t.Setenv("FLOW_HISTORY_CAPACITY", "10")
	t.Setenv("FLOW_HISTORY_ENDPOINT_ENABLED", "true")
	obs, err := observability.New(context.Background(), "history-test", "0.5.0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = obs.Shutdown(ctx)
	}()
	eng, err := engine.NewWithOptions(nil, nil, engine.Options{Observer: obs})
	if err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Name:     "GET /history-source",
		Steps:    []ir.Step{{ID: "map-result", Kind: ir.StepTransform, Transform: &ir.Transform{Value: map[string]any{"safe": true}}}},
		Response: ir.Response{Status: 200, Body: "${steps.map-result.body}"},
	}
	if _, err := eng.Execute(context.Background(), workflow, expr.Request{}, "history-request-1"); err != nil {
		t.Fatal(err)
	}
	s := NewWithObservability(&ir.Program{}, eng, obs)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/debug/executions?limit=10", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "history-request-1") || !strings.Contains(w.Body.String(), "map-result") {
		t.Fatalf("execution history missing expected metadata: status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "safe") {
		t.Fatal("execution history must not contain request/response payloads")
	}
}

func TestParallelExecutionErrorMapsNestedCause(t *testing.T) {
	s := New(&ir.Program{}, engine.New(nil, nil))
	for _, tc := range []struct {
		name  string
		cause *engine.FlowError
		want  int
	}{
		{name: "upstream timeout", cause: &engine.FlowError{Code: "FLOW_UPSTREAM_TIMEOUT"}, want: http.StatusGatewayTimeout},
		{name: "open circuit", cause: &engine.FlowError{Code: "FLOW_CIRCUIT_OPEN"}, want: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.handleExecutionError(w, "req-parallel", &engine.FlowError{Code: "FLOW_PARALLEL_EXECUTION_ERROR", Cause: tc.cause})
			if w.Code != tc.want {
				t.Fatalf("status=%d, want %d; body=%s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

func TestWriteErrorRedactsCredentialText(t *testing.T) {
	s := New(&ir.Program{}, engine.New(nil, nil))
	w := httptest.NewRecorder()
	s.writeError(w, "req-redact", http.StatusBadGateway, "FLOW_UPSTREAM_ERROR", "upstream failed: Bearer top.secret.value client_secret=hidden-value", "", "")
	body := w.Body.String()
	for _, secret := range []string{"top.secret.value", "hidden-value"} {
		if strings.Contains(body, secret) {
			t.Fatalf("response leaked secret %q: %s", secret, body)
		}
	}
}
