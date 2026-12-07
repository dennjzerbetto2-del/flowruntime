// Package observability provides FlowRuntime's operational telemetry adapters.
// It is deliberately independent from the execution engine and HTTP server.
package observability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// StepRecord stores execution metadata only; request/response payloads and headers are excluded.
type StepRecord struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Dependency string    `json:"dependency,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	DurationMS int64     `json:"durationMs"`
	Outcome    string    `json:"outcome"`
	ErrorCode  string    `json:"errorCode,omitempty"`
}

// ExecutionRecord is a bounded, in-memory diagnostic summary of a completed workflow.
type ExecutionRecord struct {
	RequestID  string       `json:"requestId"`
	Workflow   string       `json:"workflow"`
	StartedAt  time.Time    `json:"startedAt"`
	DurationMS int64        `json:"durationMs"`
	Outcome    string       `json:"outcome"`
	ErrorCode  string       `json:"errorCode,omitempty"`
	Steps      []StepRecord `json:"steps"`
}

type executionRecord struct {
	mu   sync.Mutex
	data ExecutionRecord
}

type executionRecordKey struct{}

// Runtime owns process-wide logging, tracing, metrics and readiness state.
type Runtime struct {
	logger                 *slog.Logger
	tracer                 trace.Tracer
	provider               *sdktrace.TracerProvider
	registry               *prometheus.Registry
	ready                  atomic.Bool
	circuitMu              sync.Mutex
	historyMu              sync.RWMutex
	history                []*executionRecord
	historyCapacity        int
	historyEndpointEnabled bool

	httpRequests     *prometheus.CounterVec
	httpDuration     *prometheus.HistogramVec
	workflowRuns     *prometheus.CounterVec
	workflowDuration *prometheus.HistogramVec
	stepRuns         *prometheus.CounterVec
	stepDuration     *prometheus.HistogramVec
	upstreamRequests *prometheus.CounterVec
	upstreamDuration *prometheus.HistogramVec
	circuitState     *prometheus.GaugeVec
}

// New initializes observability. OTLP tracing is enabled when the standard
// OTEL_EXPORTER_OTLP_ENDPOINT environment variable is configured. Prometheus
// metrics are always available on the handler returned by MetricsHandler.
func New(ctx context.Context, service, version string) (*Runtime, error) {
	logger := newLogger()
	historyCapacity := 500
	if raw := strings.TrimSpace(os.Getenv("FLOW_HISTORY_CAPACITY")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 0 || parsed > 5000 {
			return nil, fmt.Errorf("FLOW_HISTORY_CAPACITY must be between 0 and 5000")
		}
		historyCapacity = parsed
	}
	res, err := resource.New(ctx, resource.WithAttributes(
		attribute.String("service.name", service),
		attribute.String("service.version", version),
	))
	if err != nil {
		return nil, fmt.Errorf("create telemetry resource: %w", err)
	}

	ratio := 0.1
	if raw := strings.TrimSpace(os.Getenv("FLOW_TRACE_SAMPLE_RATIO")); raw != "" {
		parsed, parseErr := strconv.ParseFloat(raw, 64)
		if parseErr != nil || parsed < 0 || parsed > 1 {
			return nil, fmt.Errorf("FLOW_TRACE_SAMPLE_RATIO must be between 0 and 1")
		}
		ratio = parsed
	}
	providerOptions := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))),
	}
	var exporter sdktrace.SpanExporter
	if strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) != "" || strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")) != "" {
		exporter, err = otlptracehttp.New(ctx)
		if err != nil {
			return nil, fmt.Errorf("initialize OTLP trace exporter: %w", err)
		}
		providerOptions = append(providerOptions, sdktrace.WithBatcher(exporter))
	}
	provider := sdktrace.NewTracerProvider(providerOptions...)
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logger.Error("telemetry_error", "error_type", fmt.Sprintf("%T", err))
	}))

	registry := prometheus.NewRegistry()
	factory := promauto.With(registry)
	r := &Runtime{
		logger:                 logger,
		historyCapacity:        historyCapacity,
		historyEndpointEnabled: strings.EqualFold(strings.TrimSpace(os.Getenv("FLOW_HISTORY_ENDPOINT_ENABLED")), "true"),
		tracer:                 provider.Tracer("github.com/flowruntime/flowruntime"),
		provider:               provider,
		registry:               registry,
		httpRequests: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "flow_http_requests_total", Help: "Inbound HTTP requests handled by FlowRuntime.",
		}, []string{"method", "route", "status"}),
		httpDuration: factory.NewHistogramVec(prometheus.HistogramOpts{
			Name: "flow_http_request_duration_seconds", Help: "Inbound HTTP request duration in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		workflowRuns: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "flow_workflow_executions_total", Help: "Workflow executions by outcome.",
		}, []string{"workflow", "outcome"}),
		workflowDuration: factory.NewHistogramVec(prometheus.HistogramOpts{
			Name: "flow_workflow_duration_seconds", Help: "Workflow execution duration in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"workflow"}),
		stepRuns: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "flow_step_executions_total", Help: "Workflow step executions by outcome.",
		}, []string{"workflow", "step", "kind", "dependency", "outcome"}),
		stepDuration: factory.NewHistogramVec(prometheus.HistogramOpts{
			Name: "flow_step_duration_seconds", Help: "Workflow step execution duration in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"workflow", "step", "kind"}),
		upstreamRequests: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "flow_upstream_requests_total", Help: "Outbound HTTP attempts to configured dependencies.",
		}, []string{"dependency", "method", "status"}),
		upstreamDuration: factory.NewHistogramVec(prometheus.HistogramOpts{
			Name: "flow_upstream_request_duration_seconds", Help: "Outbound HTTP attempt duration in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"dependency", "method"}),
		circuitState: factory.NewGaugeVec(prometheus.GaugeOpts{
			Name: "flow_circuit_breaker_state", Help: "Current circuit breaker state (one active state per dependency).",
		}, []string{"dependency", "state"}),
	}
	return r, nil
}

func newLogger() *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FLOW_LOG_LEVEL"))) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	return slog.New(redactingHandler{next: slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})})
}

func (r *Runtime) Logger() *slog.Logger { return r.logger }

// StartHTTP extracts W3C trace context and starts an inbound server span.
// The completion callback records a low-cardinality route, status and duration.
func (r *Runtime) StartHTTP(ctx context.Context, method string, headers http.Header) (context.Context, func(route string, status int, duration time.Duration, requestID string)) {
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.HeaderCarrier(headers))
	ctx, span := r.tracer.Start(ctx, "HTTP "+method,
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attribute.String("http.request.method", method)),
	)
	return ctx, func(route string, status int, duration time.Duration, requestID string) {
		if route == "" {
			route = "unmatched"
		}
		span.SetAttributes(
			attribute.String("http.route", route),
			attribute.Int("http.response.status_code", status),
		)
		if status >= 500 {
			span.SetStatus(codes.Error, http.StatusText(status))
		}
		span.End()
		r.httpRequests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
		r.httpDuration.WithLabelValues(method, route).Observe(duration.Seconds())
		sc := trace.SpanFromContext(ctx).SpanContext()
		r.logger.Info("http_request",
			"method", method, "route", route, "status", status,
			"duration_ms", duration.Milliseconds(), "request_id", requestID,
			"trace_id", sc.TraceID().String(),
		)
	}
}

// StartWorkflow starts a workflow span and records its execution outcome.
func (r *Runtime) StartWorkflow(ctx context.Context, workflow, requestID string) (context.Context, func(error)) {
	ctx, span := r.tracer.Start(ctx, "flow.workflow",
		trace.WithAttributes(attribute.String("flow.workflow.name", workflow), attribute.String("flow.request.id", requestID)),
	)
	started := time.Now()
	record := &executionRecord{data: ExecutionRecord{RequestID: requestID, Workflow: workflow, StartedAt: started, Outcome: "running", Steps: make([]StepRecord, 0, 8)}}
	ctx = context.WithValue(ctx, executionRecordKey{}, record)
	return ctx, func(err error) {
		outcome := "success"
		if err != nil {
			outcome = "error"
			span.SetAttributes(attribute.String("flow.error.code", errorCode(err)))
			span.SetStatus(codes.Error, errorCode(err))
		}
		span.End()
		duration := time.Since(started)
		r.workflowRuns.WithLabelValues(workflow, outcome).Inc()
		r.workflowDuration.WithLabelValues(workflow).Observe(duration.Seconds())
		record.mu.Lock()
		record.data.DurationMS = duration.Milliseconds()
		record.data.Outcome = outcome
		record.data.ErrorCode = errorCode(err)
		record.mu.Unlock()
		if r.historyCapacity > 0 {
			r.historyMu.Lock()
			r.history = append(r.history, record)
			if len(r.history) > r.historyCapacity {
				r.history = append([]*executionRecord(nil), r.history[len(r.history)-r.historyCapacity:]...)
			}
			r.historyMu.Unlock()
		}
	}
}

// StartStep starts a span and records a step result. Labels are taken only from
// static workflow configuration; request IDs, URLs and payloads are never labels.
func (r *Runtime) StartStep(ctx context.Context, workflow, step, kind, dependency string) (context.Context, func(error)) {
	ctx, span := r.tracer.Start(ctx, "flow.step",
		trace.WithAttributes(
			attribute.String("flow.workflow.name", workflow),
			attribute.String("flow.step.id", step),
			attribute.String("flow.step.kind", kind),
			attribute.String("flow.dependency", dependency),
		),
	)
	started := time.Now()
	return ctx, func(err error) {
		outcome := "success"
		if err != nil {
			outcome = "error"
			span.SetAttributes(attribute.String("flow.error.code", errorCode(err)))
			span.SetStatus(codes.Error, errorCode(err))
		}
		span.End()
		duration := time.Since(started)
		r.stepRuns.WithLabelValues(workflow, step, kind, dependency, outcome).Inc()
		r.stepDuration.WithLabelValues(workflow, step, kind).Observe(duration.Seconds())
		if record, ok := ctx.Value(executionRecordKey{}).(*executionRecord); ok && record != nil {
			record.mu.Lock()
			record.data.Steps = append(record.data.Steps, StepRecord{
				ID: step, Kind: kind, Dependency: dependency, StartedAt: started,
				DurationMS: duration.Milliseconds(), Outcome: outcome, ErrorCode: errorCode(err),
			})
			record.mu.Unlock()
		}
	}
}

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		return coded.ErrorCode()
	}
	return "FLOW_INTERNAL_ERROR"
}

// History returns a newest-first snapshot of completed workflow records.
func (r *Runtime) History(limit int) []ExecutionRecord {
	if r == nil || limit <= 0 {
		return nil
	}
	r.historyMu.RLock()
	start := len(r.history) - limit
	if start < 0 {
		start = 0
	}
	selected := append([]*executionRecord(nil), r.history[start:]...)
	r.historyMu.RUnlock()
	out := make([]ExecutionRecord, 0, len(selected))
	for i := len(selected) - 1; i >= 0; i-- {
		record := selected[i]
		record.mu.Lock()
		copy := ExecutionRecord{
			RequestID: record.data.RequestID, Workflow: record.data.Workflow, StartedAt: record.data.StartedAt,
			DurationMS: record.data.DurationMS, Outcome: record.data.Outcome, ErrorCode: record.data.ErrorCode,
			Steps: append([]StepRecord(nil), record.data.Steps...),
		}
		record.mu.Unlock()
		out = append(out, copy)
	}
	return out
}

func (r *Runtime) HistoryEndpointEnabled() bool { return r != nil && r.historyEndpointEnabled }

// RecordUpstream records one actual outbound attempt; status="error" means no HTTP response was received.
func (r *Runtime) RecordUpstream(dependency, method string, status int, duration time.Duration, err error) {
	statusLabel := strconv.Itoa(status)
	if err != nil {
		statusLabel = "error"
	}
	r.upstreamRequests.WithLabelValues(dependency, strings.ToUpper(method), statusLabel).Inc()
	r.upstreamDuration.WithLabelValues(dependency, strings.ToUpper(method)).Observe(duration.Seconds())
}

func (r *Runtime) RecordCircuitBreakerState(dependency, state string) {
	r.circuitMu.Lock()
	defer r.circuitMu.Unlock()
	for _, candidate := range []string{"closed", "open", "half_open"} {
		value := 0.0
		if candidate == state {
			value = 1
		}
		r.circuitState.WithLabelValues(dependency, candidate).Set(value)
	}
}

func (r *Runtime) MetricsHandler() http.Handler {
	return promhttp.HandlerFor(r.registry, promhttp.HandlerOpts{EnableOpenMetrics: true})
}

func (r *Runtime) SetReady(ready bool) { r.ready.Store(ready) }
func (r *Runtime) Ready() bool         { return r.ready.Load() }

// Shutdown flushes pending spans. It is safe to call when OTLP export is disabled.
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r == nil || r.provider == nil {
		return nil
	}
	if err := r.provider.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("shutdown tracing provider: %w", err)
	}
	return nil
}
