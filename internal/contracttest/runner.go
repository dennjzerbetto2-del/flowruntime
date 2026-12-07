// Package contracttest runs declarative HTTP contract tests against a FlowRuntime
// configuration. Dependencies are replaced with isolated in-process mock servers.
package contracttest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/flowruntime/flowruntime/internal/compiler"
	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/engine"
	"github.com/flowruntime/flowruntime/internal/httpserver"
)

const APIVersion = "flowruntime.test/v1"
const maxFixtureBody = 1 << 20

type Suite struct {
	APIVersion string            `yaml:"apiVersion"`
	Mocks      map[string][]Mock `yaml:"mocks,omitempty"`
	Tests      []TestCase        `yaml:"tests"`
}

type Mock struct {
	Method      string       `yaml:"method"`
	Path        string       `yaml:"path"`
	RequestBody any          `yaml:"requestBody,omitempty"`
	Response    MockResponse `yaml:"response"`
}

type MockResponse struct {
	Status  int               `yaml:"status,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty"`
	Body    any               `yaml:"body,omitempty"`
}

type TestCase struct {
	Name    string          `yaml:"name"`
	Request TestRequest     `yaml:"request"`
	Expect  TestExpectation `yaml:"expect"`
}

type TestRequest struct {
	Method  string            `yaml:"method"`
	Path    string            `yaml:"path"`
	Headers map[string]string `yaml:"headers,omitempty"`
	Body    any               `yaml:"body,omitempty"`
}

type TestExpectation struct {
	Status     int               `yaml:"status"`
	Headers    map[string]string `yaml:"headers,omitempty"`
	BodyEquals any               `yaml:"bodyEquals,omitempty"`
}

type Result struct {
	Name   string
	Passed bool
	Error  string
}

// TraceEvent is a sanitized execution event suitable for local debugging. It
// deliberately excludes request/response values, URLs, headers and credentials.
type TraceEvent struct {
	Sequence   int    `json:"sequence"`
	Type       string `json:"type"`
	Step       string `json:"step,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Dependency string `json:"dependency,omitempty"`
	Method     string `json:"method,omitempty"`
	Status     int    `json:"status,omitempty"`
	DurationMS int64  `json:"durationMs,omitempty"`
	Error      string `json:"error,omitempty"`
}

// SimulationResult contains one isolated execution against in-process mocks.
type SimulationResult struct {
	Name           string       `json:"name"`
	Passed         bool         `json:"passed"`
	ExpectedStatus int          `json:"expectedStatus"`
	ActualStatus   int          `json:"actualStatus"`
	Error          string       `json:"error,omitempty"`
	Trace          []TraceEvent `json:"trace"`
}

type traceObserver struct {
	mu     sync.Mutex
	events []TraceEvent
}

func newTraceObserver() *traceObserver { return &traceObserver{} }
func (o *traceObserver) append(event TraceEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	event.Sequence = len(o.events) + 1
	o.events = append(o.events, event)
}
func (o *traceObserver) StartWorkflow(ctx context.Context, _, _ string) (context.Context, func(error)) {
	started := time.Now()
	o.append(TraceEvent{Type: "workflow.started"})
	return ctx, func(err error) {
		event := TraceEvent{Type: "workflow.completed", DurationMS: time.Since(started).Milliseconds()}
		if err != nil {
			event.Type = "workflow.failed"
			event.Error = safeTraceError(err)
		}
		o.append(event)
	}
}
func (o *traceObserver) StartStep(ctx context.Context, _, step, kind, dependency string) (context.Context, func(error)) {
	started := time.Now()
	o.append(TraceEvent{Type: "step.started", Step: step, Kind: kind, Dependency: dependency})
	return ctx, func(err error) {
		event := TraceEvent{Type: "step.completed", Step: step, Kind: kind, Dependency: dependency, DurationMS: time.Since(started).Milliseconds()}
		if err != nil {
			event.Type = "step.failed"
			event.Error = safeTraceError(err)
		}
		o.append(event)
	}
}
func (o *traceObserver) RecordUpstream(dependency, method string, status int, duration time.Duration, err error) {
	event := TraceEvent{Type: "upstream.mock_response", Dependency: dependency, Method: method, Status: status, DurationMS: duration.Milliseconds()}
	if err != nil {
		event.Error = safeTraceError(err)
	}
	o.append(event)
}
func (*traceObserver) RecordCircuitBreakerState(string, string) {}
func (o *traceObserver) snapshot() []TraceEvent {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]TraceEvent(nil), o.events...)
}

func safeTraceError(err error) string {
	if err == nil {
		return ""
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) && coded.ErrorCode() != "" {
		return coded.ErrorCode()
	}
	return "FLOW_EXECUTION_ERROR"
}

// Simulate runs one named contract case with every dependency redirected to an
// in-process mock server. It never uses the configured downstream URLs.
func Simulate(cfg *config.Config, suite *Suite, testName string) (SimulationResult, error) {
	if cfg == nil || suite == nil {
		return SimulationResult{}, fmt.Errorf("simulation requires config and suite")
	}
	if suite.APIVersion != APIVersion {
		return SimulationResult{}, fmt.Errorf("unsupported contract suite apiVersion %q", suite.APIVersion)
	}
	var selected *TestCase
	for i := range suite.Tests {
		if suite.Tests[i].Name == testName {
			selected = &suite.Tests[i]
			break
		}
	}
	if selected == nil {
		return SimulationResult{}, fmt.Errorf("simulation test %q not found", testName)
	}
	for name := range suite.Mocks {
		if _, ok := cfg.Dependencies[name]; !ok {
			return SimulationResult{}, fmt.Errorf("contract mocks reference unknown dependency %q", name)
		}
	}
	// Validate and compile the original configuration first. The second compile
	// below only changes the transport boundary for the isolated simulation.
	if _, err := compiler.Compile(cfg); err != nil {
		return SimulationResult{}, fmt.Errorf("workflow compilation error: %w", err)
	}
	mockServers := make(map[string]*httptest.Server, len(cfg.Dependencies))
	defer func() {
		for _, server := range mockServers {
			server.Close()
		}
	}()
	for name := range cfg.Dependencies {
		mockServers[name] = httptest.NewServer(newMockHandler(suite.Mocks[name]))
	}
	local := *cfg
	local.Dependencies = make(map[string]config.DependencyConfig, len(cfg.Dependencies))
	for name, dependency := range cfg.Dependencies {
		dependency.BaseURL = mockServers[name].URL
		// Security transports are intentionally outside this simulation. Strip
		// their configuration so HTTPS-only TLS constraints do not reject the
		// local HTTP mock and no OAuth2 credentials/token endpoints are touched.
		dependency.TLS = nil
		dependency.Auth = nil
		local.Dependencies[name] = dependency
	}
	program, err := compiler.Compile(&local)
	if err != nil {
		return SimulationResult{}, fmt.Errorf("compile FlowRuntime config: %w", err)
	}
	observer := newTraceObserver()
	eng, err := engine.NewWithOptions(program.Dependencies, nil, engine.Options{MaxConcurrentCalls: program.Runtime.MaxConcurrentCalls, MaxConcurrentBranches: program.Runtime.MaxConcurrentBranches, Observer: observer})
	if err != nil {
		return SimulationResult{}, fmt.Errorf("initialize simulation engine: %w", err)
	}
	handler := httpserver.New(program, eng)
	caseResult, actualStatus, _ := executeCaseDetailed(handler, *selected)
	result := SimulationResult{Name: selected.Name, Passed: caseResult.Passed, ExpectedStatus: selected.Expect.Status, ActualStatus: actualStatus, Trace: observer.snapshot()}
	if !caseResult.Passed {
		result.Error = "one or more response expectations were not met"
	}
	return result, nil
}

// LoadSuite reads one strict YAML contract suite.
func LoadSuite(path string) (*Suite, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open contract suite %s: %w", path, err)
	}
	defer f.Close()
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	var suite Suite
	if err := dec.Decode(&suite); err != nil {
		return nil, fmt.Errorf("decode contract suite: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, fmt.Errorf("contract suite must contain exactly one YAML document")
	} else if err != io.EOF {
		return nil, fmt.Errorf("decode trailing contract suite document: %w", err)
	}
	if suite.APIVersion != APIVersion {
		return nil, fmt.Errorf("contract suite apiVersion must be %q", APIVersion)
	}
	if len(suite.Tests) == 0 {
		return nil, fmt.Errorf("contract suite must define at least one test")
	}
	for i, tc := range suite.Tests {
		if strings.TrimSpace(tc.Name) == "" {
			return nil, fmt.Errorf("tests[%d].name must not be empty", i)
		}
		if strings.TrimSpace(tc.Request.Method) == "" || !strings.HasPrefix(tc.Request.Path, "/") {
			return nil, fmt.Errorf("tests[%d].request requires method and an absolute path", i)
		}
		if tc.Expect.Status < 100 || tc.Expect.Status > 599 {
			return nil, fmt.Errorf("tests[%d].expect.status must be an HTTP status", i)
		}
	}
	for dependency, mocks := range suite.Mocks {
		if strings.TrimSpace(dependency) == "" {
			return nil, fmt.Errorf("mock dependency name must not be empty")
		}
		for i, mock := range mocks {
			if strings.TrimSpace(mock.Method) == "" || !strings.HasPrefix(mock.Path, "/") {
				return nil, fmt.Errorf("mocks.%s[%d] requires method and an absolute path", dependency, i)
			}
			if mock.Response.Status != 0 && (mock.Response.Status < 100 || mock.Response.Status > 599) {
				return nil, fmt.Errorf("mocks.%s[%d].response.status must be an HTTP status", dependency, i)
			}
		}
	}
	return &suite, nil
}

// Run executes all cases. The input config is copied before dependency URLs are
// overridden, so callers can reuse the original config safely.
func Run(cfg *config.Config, suite *Suite) ([]Result, error) {
	if cfg == nil || suite == nil {
		return nil, fmt.Errorf("contract runner requires config and suite")
	}
	if suite.APIVersion != APIVersion {
		return nil, fmt.Errorf("unsupported contract suite apiVersion %q", suite.APIVersion)
	}

	for name := range suite.Mocks {
		if _, ok := cfg.Dependencies[name]; !ok {
			return nil, fmt.Errorf("contract mocks reference unknown dependency %q", name)
		}
	}
	// Every dependency is redirected to an in-process mock, even when no fixture
	// was declared. An unmatched call then fails locally instead of reaching a
	// real downstream service during a contract test.
	mockServers := make(map[string]*httptest.Server, len(cfg.Dependencies))
	defer func() {
		for _, server := range mockServers {
			server.Close()
		}
	}()
	for name := range cfg.Dependencies {
		mockServers[name] = httptest.NewServer(newMockHandler(suite.Mocks[name]))
	}

	local := *cfg
	local.Dependencies = make(map[string]config.DependencyConfig, len(cfg.Dependencies))
	for name, dependency := range cfg.Dependencies {
		dependency.BaseURL = mockServers[name].URL
		local.Dependencies[name] = dependency
	}
	program, err := compiler.Compile(&local)
	if err != nil {
		return nil, fmt.Errorf("compile FlowRuntime config: %w", err)
	}
	eng, err := engine.NewWithOptions(program.Dependencies, nil, engine.Options{MaxConcurrentCalls: program.Runtime.MaxConcurrentCalls, MaxConcurrentBranches: program.Runtime.MaxConcurrentBranches})
	if err != nil {
		return nil, fmt.Errorf("initialize engine: %w", err)
	}
	handler := httpserver.New(program, eng)

	results := make([]Result, 0, len(suite.Tests))
	for _, tc := range suite.Tests {
		results = append(results, executeCase(handler, tc))
	}
	return results, nil
}

func executeCase(handler http.Handler, tc TestCase) Result {
	result, _, _ := executeCaseDetailed(handler, tc)
	return result
}

func executeCaseDetailed(handler http.Handler, tc TestCase) (Result, int, any) {
	result := Result{Name: tc.Name}
	var body io.Reader
	if tc.Request.Body != nil {
		data, err := json.Marshal(tc.Request.Body)
		if err != nil {
			result.Error = "encode request body: " + err.Error()
			return result, 0, nil
		}
		body = bytes.NewReader(data)
	}
	req := httptest.NewRequest(strings.ToUpper(tc.Request.Method), tc.Request.Path, body)
	for key, value := range tc.Request.Headers {
		req.Header.Set(key, value)
	}
	if tc.Request.Body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	response := recorder.Result()
	defer response.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(response.Body, maxFixtureBody+1))
	if readErr != nil {
		result.Error = "read response body: " + readErr.Error()
		return result, response.StatusCode, nil
	}
	if len(data) > maxFixtureBody {
		result.Error = "response body exceeds contract test limit"
		return result, response.StatusCode, nil
	}
	var actual any
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &actual); err != nil {
			actual = strings.TrimSpace(string(data))
		}
	}
	if response.StatusCode != tc.Expect.Status {
		result.Error = fmt.Sprintf("status: expected %d, got %d; response body: %s", tc.Expect.Status, response.StatusCode, strings.TrimSpace(string(data)))
		return result, response.StatusCode, actual
	}
	for key, expected := range tc.Expect.Headers {
		if actualHeader := response.Header.Get(key); actualHeader != expected {
			result.Error = fmt.Sprintf("header %s: expected %q, got %q", key, expected, actualHeader)
			return result, response.StatusCode, actual
		}
	}
	if tc.Expect.BodyEquals != nil {
		expected, err := normalizeJSON(tc.Expect.BodyEquals)
		if err != nil {
			result.Error = "encode expected body: " + err.Error()
			return result, response.StatusCode, actual
		}
		if !reflect.DeepEqual(expected, actual) {
			result.Error = fmt.Sprintf("body mismatch: expected %#v, got %#v", expected, actual)
			return result, response.StatusCode, actual
		}
	}
	result.Passed = true
	return result, response.StatusCode, actual
}

func normalizeJSON(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var normalized any
	if err := json.Unmarshal(data, &normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}

func newMockHandler(fixtures []Mock) http.Handler {
	var mu sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(io.LimitReader(r.Body, maxFixtureBody+1))
		if err != nil || len(data) > maxFixtureBody {
			http.Error(w, "mock request body invalid or too large", http.StatusBadRequest)
			return
		}
		var actualBody any
		if len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &actualBody); err != nil {
				http.Error(w, "mock expects a JSON request body", http.StatusBadRequest)
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for _, fixture := range fixtures {
			if !strings.EqualFold(fixture.Method, r.Method) || fixture.Path != r.URL.Path {
				continue
			}
			if fixture.RequestBody != nil {
				expectedBody, err := normalizeJSON(fixture.RequestBody)
				if err != nil || !reflect.DeepEqual(expectedBody, actualBody) {
					continue
				}
			}
			status := fixture.Response.Status
			if status == 0 {
				status = http.StatusOK
			}
			for key, value := range fixture.Response.Headers {
				w.Header().Set(key, value)
			}
			if fixture.Response.Body != nil && w.Header().Get("Content-Type") == "" {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(status)
			if fixture.Response.Body != nil {
				_ = json.NewEncoder(w).Encode(fixture.Response.Body)
			}
			return
		}
		http.Error(w, "FLOW_MOCK_NOT_FOUND: no fixture matched request", http.StatusNotImplemented)
	})
}
