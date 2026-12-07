package observability

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestRuntime(t *testing.T) *Runtime {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("FLOW_TRACE_SAMPLE_RATIO", "0")
	t.Setenv("FLOW_HISTORY_CAPACITY", "2")
	t.Setenv("FLOW_HISTORY_ENDPOINT_ENABLED", "true")
	r, err := New(context.Background(), "test", "0.5.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := r.Shutdown(ctx); err != nil {
			t.Errorf("shutdown runtime: %v", err)
		}
	})
	return r
}

func TestRuntimeRecordsBoundedExecutionHistoryAndMetrics(t *testing.T) {
	r := newTestRuntime(t)
	for _, id := range []string{"request-1", "request-2", "request-3"} {
		ctx, finishWorkflow := r.StartWorkflow(context.Background(), "GET /items", id)
		_, finishStep := r.StartStep(ctx, "GET /items", "load", "call", "catalog")
		finishStep(nil)
		finishWorkflow(nil)
	}
	r.RecordUpstream("catalog", "GET", 200, 12*time.Millisecond, nil)
	r.RecordCircuitBreakerState("catalog", "closed")

	history := r.History(10)
	if len(history) != 2 {
		t.Fatalf("history length=%d, want bounded length 2", len(history))
	}
	if history[0].RequestID != "request-3" || history[1].RequestID != "request-2" {
		t.Fatalf("history is not newest-first: %#v", history)
	}
	if len(history[0].Steps) != 1 || history[0].Steps[0].Dependency != "catalog" {
		t.Fatalf("step metadata missing: %#v", history[0])
	}

	w := httptest.NewRecorder()
	r.MetricsHandler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	body := w.Body.String()
	for _, metric := range []string{
		"flow_workflow_executions_total",
		"flow_step_executions_total",
		"flow_upstream_requests_total",
		"flow_circuit_breaker_state",
	} {
		if !strings.Contains(body, metric) {
			t.Errorf("metrics output does not contain %q", metric)
		}
	}
}

func TestRuntimeRejectsInvalidHistoryCapacity(t *testing.T) {
	t.Setenv("FLOW_HISTORY_CAPACITY", "-1")
	t.Setenv("FLOW_TRACE_SAMPLE_RATIO", "0")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	if _, err := New(context.Background(), "test", "0.5.0"); err == nil {
		t.Fatal("expected invalid history capacity to fail initialization")
	}
}

func TestRedactingHandlerSanitizesNestedStructuredAttributes(t *testing.T) {
	var output strings.Builder
	handler := redactingHandler{next: slog.NewTextHandler(&output, nil)}
	record := slog.NewRecord(time.Now(), slog.LevelError, "request failed with Bearer inline.access.token", 0)
	record.AddAttrs(
		slog.String("authorization", "Bearer structured.access.token"),
		slog.Group("identity",
			slog.String("client_secret", "nested-client-secret"),
			slog.String("issuer", "https://issuer.example/"),
		),
		slog.Any("opaque", map[string]string{"password": "opaque-secret"}),
	)
	if err := handler.Handle(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	got := output.String()
	for _, secret := range []string{"inline.access.token", "structured.access.token", "nested-client-secret", "opaque-secret"} {
		if strings.Contains(got, secret) {
			t.Fatalf("structured log leaked %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "REDACTED") {
		t.Fatalf("expected redaction markers in output: %s", got)
	}
}
