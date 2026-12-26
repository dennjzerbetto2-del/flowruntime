package httpserver

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/flowruntime/flowruntime/internal/engine"
	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/monitor"
	"github.com/flowruntime/flowruntime/internal/observability"
	"github.com/flowruntime/flowruntime/internal/security"
)

type Server struct {
	program         *ir.Program
	engine          *engine.Engine
	observability   *observability.Runtime
	monitor         *monitor.Monitor
	sequence        atomic.Uint64
	maxRequestBytes int64
}

func New(program *ir.Program, e *engine.Engine) *Server {
	return NewWithObservability(program, e, nil)
}

func NewWithObservability(program *ir.Program, e *engine.Engine, obs *observability.Runtime) *Server {
	return NewWithMonitor(program, e, obs, nil)
}

// NewWithMonitor instruments incoming workflow requests when a separately
// served monitor is provided. Existing constructors leave monitoring disabled.
func NewWithMonitor(program *ir.Program, e *engine.Engine, obs *observability.Runtime, m *monitor.Monitor) *Server {
	return &Server{program: program, engine: e, observability: obs, monitor: m, maxRequestBytes: 1 << 20}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	recorder := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
	w = recorder
	requestID := r.Header.Get("X-Request-ID")
	if !validRequestID(requestID) {
		requestID = s.newRequestID()
	}
	w.Header().Set("X-Request-ID", requestID)
	started := time.Now()
	route := "unmatched"
	finishHTTP := func(string, int, time.Duration, string) {}
	if s.observability != nil {
		ctx, finish := s.observability.StartHTTP(r.Context(), r.Method, r.Header)
		r = r.WithContext(ctx)
		finishHTTP = finish
	}
	defer func() { finishHTTP(route, recorder.status, time.Since(started), requestID) }()

	if s.serveInternal(w, r, &route, requestID) {
		return
	}
	endpoint, pathParams, foundPath, foundMethod := s.findEndpoint(r.Method, r.URL.Path)
	if foundPath {
		for _, ep := range s.program.Endpoints {
			if ep.Path == endpoint.Path {
				route = ep.Path
				break
			}
		}
	}
	if s.monitor != nil {
		finish := s.monitor.Start(requestID, r.Method, route, started)
		defer func() {
			status := recorder.status
			if !recorder.wroteHeader {
				status = 0
			}
			finish(status)
		}()
	}
	if !foundPath {
		s.writeError(w, requestID, http.StatusNotFound, "FLOW_ROUTE_NOT_FOUND", "route not found", "", "")
		return
	}
	if !foundMethod {
		s.writeError(w, requestID, http.StatusMethodNotAllowed, "FLOW_METHOD_NOT_ALLOWED", "method not allowed", "", "")
		return
	}
	var body any
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, s.maxRequestBytes+1))
		if err != nil {
			s.writeError(w, requestID, http.StatusBadRequest, "FLOW_INVALID_REQUEST", "could not read request body", "", "")
			return
		}
		if int64(len(raw)) > s.maxRequestBytes {
			s.writeError(w, requestID, http.StatusRequestEntityTooLarge, "FLOW_REQUEST_TOO_LARGE", "request body exceeds configured limit", "", "")
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				s.writeError(w, requestID, http.StatusBadRequest, "FLOW_INVALID_JSON", "request body must be valid JSON", "", "")
				return
			}
		}
	}
	query := map[string]any{}
	for k, v := range r.URL.Query() {
		if len(v) == 1 {
			query[k] = v[0]
		} else {
			query[k] = v
		}
	}
	headers := map[string]string{}
	for k, v := range r.Header {
		if len(v) > 0 {
			headers[k] = v[0]
		}
	}
	result, err := s.engine.Execute(r.Context(), endpoint.Workflow, expr.Request{Path: pathParams, Query: query, Headers: headers, Body: body}, requestID)
	if err != nil {
		s.handleExecutionError(w, requestID, err)
		return
	}
	status := result.Status
	if status == 0 {
		status = http.StatusOK
	}
	if result.Body == nil {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(result.Body)
}

func (s *Server) serveInternal(w http.ResponseWriter, r *http.Request, route *string, requestID string) bool {
	switch r.URL.Path {
	case "/health/live":
		*route = "/health/live"
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		writeHealth(w, http.StatusOK, "ok")
		return true
	case "/health/ready":
		*route = "/health/ready"
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if s.observability != nil && !s.observability.Ready() {
			writeHealth(w, http.StatusServiceUnavailable, "not_ready")
			return true
		}
		writeHealth(w, http.StatusOK, "ready")
		return true
	case "/metrics":
		*route = "/metrics"
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if s.observability == nil {
			http.NotFound(w, r)
			return true
		}
		s.observability.MetricsHandler().ServeHTTP(w, r)
		return true
	case "/debug/executions":
		*route = "/debug/executions"
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if s.observability == nil || !s.observability.HistoryEndpointEnabled() {
			http.NotFound(w, r)
			return true
		}
		limit := 100
		if raw := r.URL.Query().Get("limit"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > 500 {
				s.writeError(w, requestID, http.StatusBadRequest, "FLOW_INVALID_HISTORY_LIMIT", "limit must be between 1 and 500", "", "")
				return true
			}
			limit = parsed
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"executions": s.observability.History(limit)})
		return true
	default:
		return false
	}
}

func writeHealth(w http.ResponseWriter, status int, state string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": state})
}

func validRequestID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, ch := range value {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' || ch == ':' {
			continue
		}
		return false
	}
	return true
}

func (s *Server) newRequestID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return "flow-" + hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("flow-%d", s.sequence.Add(1))
}

type responseRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *responseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *responseRecorder) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}
	r.status = status
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(status)
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(p)
}

func (r *responseRecorder) Flush() {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (r *responseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

func (r *responseRecorder) Push(target string, opts *http.PushOptions) error {
	pusher, ok := r.ResponseWriter.(http.Pusher)
	if !ok {
		return http.ErrNotSupported
	}
	return pusher.Push(target, opts)
}

func (s *Server) findEndpoint(method, path string) (ir.Endpoint, map[string]any, bool, bool) {
	if s.program == nil {
		return ir.Endpoint{}, nil, false, false
	}
	var pathEndpoint ir.Endpoint
	var pathParams map[string]any
	foundPath := false
	for _, ep := range s.program.Endpoints {
		params, ok := matchPath(ep.Path, path)
		if !ok {
			continue
		}
		if !foundPath {
			pathEndpoint, pathParams, foundPath = ep, params, true
		}
		if strings.EqualFold(ep.Method, method) {
			return ep, params, true, true
		}
	}
	return pathEndpoint, pathParams, foundPath, false
}

func matchPath(pattern, path string) (map[string]any, bool) {
	pp, ap := splitPath(pattern), splitPath(path)
	if len(pp) != len(ap) {
		return nil, false
	}
	params := map[string]any{}
	for i, p := range pp {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") && len(p) > 2 {
			params[p[1:len(p)-1]] = ap[i]
		} else if p != ap[i] {
			return nil, false
		}
	}
	return params, true
}
func splitPath(p string) []string {
	if p == "/" {
		return nil
	}
	return strings.Split(strings.Trim(p, "/"), "/")
}

func (s *Server) handleExecutionError(w http.ResponseWriter, requestID string, err error) {
	var fe *engine.FlowError
	if errors.As(err, &fe) {
		if s.observability != nil {
			s.observability.Logger().Error("workflow_failed", "request_id", requestID, "code", fe.Code, "step", fe.Step, "dependency", fe.Dependency)
		}
		status := http.StatusInternalServerError
		switch fe.Code {
		case "FLOW_UPSTREAM_HTTP_ERROR", "FLOW_UPSTREAM_ERROR":
			status = http.StatusBadGateway
		case "FLOW_PARALLEL_EXECUTION_ERROR":
			status = http.StatusBadGateway
			var nested *engine.FlowError
			if errors.As(fe.Cause, &nested) {
				switch nested.Code {
				case "FLOW_UPSTREAM_TIMEOUT", "FLOW_EXECUTION_TIMEOUT", "FLOW_PARALLEL_TIMEOUT", "FLOW_EXECUTION_CANCELLED":
					status = http.StatusGatewayTimeout
				case "FLOW_CIRCUIT_OPEN", "FLOW_CONCURRENCY_TIMEOUT":
					status = http.StatusServiceUnavailable
				}
			}
		case "FLOW_CIRCUIT_OPEN", "FLOW_CONCURRENCY_TIMEOUT":
			status = http.StatusServiceUnavailable
		case "FLOW_UPSTREAM_TIMEOUT", "FLOW_EXECUTION_TIMEOUT", "FLOW_PARALLEL_TIMEOUT", "FLOW_EXECUTION_CANCELLED":
			status = http.StatusGatewayTimeout
		case "FLOW_IDEMPOTENCY_KEY_INVALID":
			status = http.StatusBadRequest
		case "FLOW_EXPRESSION_ERROR", "FLOW_INVALID_UPSTREAM_PATH":
			status = http.StatusInternalServerError
		}
		s.writeError(w, requestID, status, fe.Code, fe.Message, fe.Step, fe.Dependency)
		return
	}
	if s.observability != nil {
		s.observability.Logger().Error("workflow_failed", "request_id", requestID, "code", "FLOW_INTERNAL_ERROR")
	}
	s.writeError(w, requestID, http.StatusInternalServerError, "FLOW_INTERNAL_ERROR", "internal workflow error", "", "")
}
func (s *Server) writeError(w http.ResponseWriter, requestID string, status int, code, message, step, dependency string) {
	type errorBody struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		RequestID  string `json:"requestId"`
		Step       string `json:"step,omitempty"`
		Dependency string `json:"dependency,omitempty"`
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	message = security.RedactText(message)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": errorBody{Code: code, Message: message, RequestID: requestID, Step: step, Dependency: dependency}})
}
