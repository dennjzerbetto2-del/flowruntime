# FlowRuntime Execution Engine — v0.5 Production readiness

Status: **implemented in the v0.5.0 source tree; real-dependency verification pending in the build environment**.

## 1. Scope

v0.5 keeps the v0.4 execution model unchanged and adds an operational layer around it:

- structured JSON logging with `log/slog`;
- OpenTelemetry traces for inbound HTTP, workflow, step and outbound HTTP attempts;
- W3C Trace Context propagation to downstream services;
- Prometheus metrics;
- liveness and readiness endpoints;
- bounded in-memory execution history with payload/header exclusion;
- graceful shutdown with readiness withdrawal and request-context cancellation on timeout.

The execution engine depends on a small `Observer` interface. It does not import Prometheus or OpenTelemetry packages. The adapter in `internal/observability` implements that interface.

## 2. Observability architecture

```text
HTTP request
  -> request-id validation/generation
  -> inbound OTel span (extract traceparent)
  -> workflow span
  -> step spans
  -> outbound HTTP client spans (inject traceparent)
  -> response

Observer -> Prometheus counters/histograms + bounded execution history
HTTP server -> slog JSON access record
```

### Tracing

- Inbound server span: HTTP method, configured route and response status.
- Workflow span: workflow name and request ID.
- Step span: workflow, step ID, step kind and configured dependency.
- Outbound client span: HTTP method, dependency and server hostname; no full URL or payload attributes.
- W3C `traceparent` and baggage are extracted inbound; the configured propagator is injected outbound.
- OTLP/HTTP export is activated only when `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is configured.
- Sampling is controlled by `FLOW_TRACE_SAMPLE_RATIO` (default `0.1`, range `0..1`). Parent sampling decisions are respected.

### Metrics

The `/metrics` endpoint exposes at least:

- `flow_http_requests_total{method,route,status}`
- `flow_http_request_duration_seconds{method,route}`
- `flow_workflow_executions_total{workflow,outcome}`
- `flow_workflow_duration_seconds{workflow}`
- `flow_step_executions_total{workflow,step,kind,dependency,outcome}`
- `flow_step_duration_seconds{workflow,step,kind}`
- `flow_upstream_requests_total{dependency,method,status}`
- `flow_upstream_request_duration_seconds{dependency,method}`
- `flow_circuit_breaker_state{dependency,state}`

Labels use configured route/workflow/step/dependency values. Request IDs, user-provided paths, full URLs, headers and payloads are never metric labels.

### Logging and privacy

- JSON logs are emitted through `log/slog`.
- HTTP access records include method, configured route, status, duration, request ID and trace ID.
- Request/response bodies, authorization headers, cookies, arbitrary headers and query strings are not logged.
- Request IDs are accepted only when 1–128 characters from `[A-Za-z0-9._:-]`; otherwise a random local ID is generated.

## 3. Execution history

A bounded in-memory ring stores completed workflow summaries. Default capacity is 500; `FLOW_HISTORY_CAPACITY` accepts `0..5000`. Capacity `0` disables storage.

Each record contains request ID, workflow, start time, duration, outcome, stable error code and per-step metadata. It deliberately excludes request/response payloads and headers. The ring is process-local and is lost on restart; it is diagnostic history, not an audit ledger or durable workflow store.

`GET /debug/executions?limit=100` is disabled by default. Enable it with `FLOW_HISTORY_ENDPOINT_ENABLED=true`; the endpoint should be reachable only from a trusted operations network because it exposes request identifiers and workflow timing.

## 4. Health and readiness

- `GET /health/live`: returns 200 while the process can serve requests.
- `GET /health/ready`: returns 503 until the listener is bound and during shutdown; otherwise 200.
- `GET /metrics`: Prometheus exposition.
- `GET /debug/executions`: optional, disabled by default.

These paths are reserved and rejected by config validation if declared as business endpoints.

The health endpoints do not currently perform active downstream dependency checks. A dependency outage should normally be handled by timeout/retry/circuit-breaker policy rather than making the whole replica unready.

## 5. Graceful shutdown

1. Receive `SIGINT` or `SIGTERM`.
2. Mark readiness false so the orchestrator stops routing new traffic.
3. Wait `FLOW_SHUTDOWN_DRAIN` (default `1s`) for readiness propagation.
4. Call `http.Server.Shutdown` with `FLOW_SHUTDOWN_TIMEOUT` (default `15s`).
5. If draining times out, cancel the server base context and force-close connections; in-flight workflow contexts are cancelled.
6. Flush pending spans with a bounded shutdown context.

Both duration variables accept Go duration syntax. Invalid or negative values fall back to defaults.

## 6. Environment variables

| Variable | Default | Meaning |
|---|---:|---|
| `FLOW_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `FLOW_TRACE_SAMPLE_RATIO` | `0.1` | OTel trace sampling ratio, `0..1` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset | OTLP/HTTP collector endpoint |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | unset | Trace-specific OTLP/HTTP endpoint |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` | Use OTLP/HTTP; this build does not include the gRPC exporter |
| `FLOW_HISTORY_CAPACITY` | `500` | In-memory completed execution records, `0..5000` |
| `FLOW_HISTORY_ENDPOINT_ENABLED` | `false` | Enables `/debug/executions` |
| `FLOW_SHUTDOWN_DRAIN` | `1s` | Readiness propagation delay |
| `FLOW_SHUTDOWN_TIMEOUT` | `15s` | Graceful HTTP drain timeout |

## 7. Operational deployment notes

The metrics and health endpoints share the main HTTP listener. Restrict `/metrics` and `/debug/executions` at the ingress/network-policy layer; do not expose the execution-history endpoint publicly. Configure the OTLP endpoint to an OpenTelemetry Collector reachable from the container.

Example Kubernetes probes:

```yaml
livenessProbe:
  httpGet:
    path: /health/live
    port: 8080
readinessProbe:
  httpGet:
    path: /health/ready
    port: 8080
```

## 8. Explicit non-goals

v0.5 does not add durable history, asynchronous workflows, inbound authentication, OAuth2 client credentials, mTLS configuration, distributed circuit-breaker state, or a separate management listener. Those require separate design decisions and are not implied by the in-memory diagnostic history.
