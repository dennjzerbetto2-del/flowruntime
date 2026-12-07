package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/compiler"
	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/httpclient"
	"github.com/flowruntime/flowruntime/internal/ir"
)

type scriptedHTTPDoer struct {
	mu    sync.Mutex
	calls int
	do    func(int, httpclient.Request) (httpclient.Result, error)
}

func (s *scriptedHTTPDoer) Do(_ context.Context, request httpclient.Request) (httpclient.Result, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.mu.Unlock()
	return s.do(call, request)
}

func (s *scriptedHTTPDoer) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func TestCallRetriesConfiguredStatusAndKeepsIdempotencyKey(t *testing.T) {
	var keys []string
	client := &scriptedHTTPDoer{do: func(call int, request httpclient.Request) (httpclient.Result, error) {
		keys = append(keys, request.Headers["Idempotency-Key"])
		if call < 3 {
			return httpclient.Result{Status: http.StatusServiceUnavailable}, nil
		}
		return httpclient.Result{Status: http.StatusOK, Body: map[string]any{"ok": true}}, nil
	}}
	engine := New(map[string]ir.Dependency{"payment": {BaseURL: "http://payment.local"}}, client)
	workflow := ir.Workflow{Timeout: time.Second, Steps: []ir.Step{{
		ID: "payment", Kind: ir.StepCall,
		Call: &ir.Call{
			Dependency: "payment", Method: "POST", Path: "/payments", IdempotencyKey: "order-123",
			Retry: &ir.RetryPolicy{MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: 2 * time.Millisecond, RetryOnStatuses: []int{503}},
		},
	}}, Response: ir.Response{Body: "${steps.payment.body}"}}
	got, err := engine.Execute(context.Background(), workflow, expr.Request{}, "retry-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Body.(map[string]any)["ok"] != true {
		t.Fatalf("unexpected response: %#v", got.Body)
	}
	if client.Calls() != 3 {
		t.Fatalf("attempts=%d, want 3", client.Calls())
	}
	if len(keys) != 3 || keys[0] != "order-123" || keys[1] != keys[0] || keys[2] != keys[0] {
		t.Fatalf("idempotency key changed across attempts: %#v", keys)
	}
}

func TestRetryOnErrorsOnlyRetriesTransportFailures(t *testing.T) {
	client := &scriptedHTTPDoer{do: func(call int, _ httpclient.Request) (httpclient.Result, error) {
		if call == 1 {
			return httpclient.Result{}, &httpclient.TransportError{Err: errors.New("connection reset")}
		}
		return httpclient.Result{Status: http.StatusOK, Body: "ok"}, nil
	}}
	engine := New(map[string]ir.Dependency{"catalog": {BaseURL: "http://catalog.local"}}, client)
	workflow := ir.Workflow{Steps: []ir.Step{{ID: "catalog", Kind: ir.StepCall, Call: &ir.Call{
		Dependency: "catalog", Method: "GET", Path: "/items",
		Retry: &ir.RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RetryOnErrors: true},
	}}}}
	if _, err := engine.Execute(context.Background(), workflow, expr.Request{}, "retry-network"); err != nil {
		t.Fatal(err)
	}
	if client.Calls() != 2 {
		t.Fatalf("attempts=%d, want 2", client.Calls())
	}
}

func TestRetryBackoffConsumesDependencyTimeoutBudget(t *testing.T) {
	client := &scriptedHTTPDoer{do: func(_ int, _ httpclient.Request) (httpclient.Result, error) {
		return httpclient.Result{Status: http.StatusServiceUnavailable}, nil
	}}
	engine := New(map[string]ir.Dependency{"catalog": {BaseURL: "http://catalog.local", Timeout: 15 * time.Millisecond}}, client)
	workflow := ir.Workflow{Timeout: time.Second, Steps: []ir.Step{{ID: "catalog", Kind: ir.StepCall, Call: &ir.Call{
		Dependency: "catalog", Method: "GET", Path: "/items",
		Retry: &ir.RetryPolicy{MaxAttempts: 3, InitialBackoff: 50 * time.Millisecond, MaxBackoff: 50 * time.Millisecond, RetryOnStatuses: []int{503}},
	}}}}
	_, err := engine.Execute(context.Background(), workflow, expr.Request{}, "retry-budget")
	var flowErr *FlowError
	if !errors.As(err, &flowErr) || flowErr.Code != "FLOW_UPSTREAM_TIMEOUT" {
		t.Fatalf("expected dependency timeout, got %v", err)
	}
	if client.Calls() != 1 {
		t.Fatalf("attempts=%d, want 1 because backoff exhausted the dependency budget", client.Calls())
	}
}

func TestCircuitBreakerOpensAndAllowsHalfOpenProbe(t *testing.T) {
	client := &scriptedHTTPDoer{do: func(call int, _ httpclient.Request) (httpclient.Result, error) {
		if call == 1 {
			return httpclient.Result{Status: http.StatusServiceUnavailable}, nil
		}
		return httpclient.Result{Status: http.StatusOK, Body: "recovered"}, nil
	}}
	dependencies := map[string]ir.Dependency{"inventory": {
		BaseURL:        "http://inventory.local",
		CircuitBreaker: &ir.CircuitBreakerPolicy{FailureThreshold: 1, OpenDuration: 20 * time.Millisecond, HalfOpenMaxCalls: 1},
	}}
	engine := New(dependencies, client)
	workflow := ir.Workflow{Steps: []ir.Step{{ID: "inventory", Kind: ir.StepCall, Call: &ir.Call{Dependency: "inventory", Method: "GET", Path: "/items"}}}, Response: ir.Response{Body: "${steps.inventory.body}"}}

	_, firstErr := engine.Execute(context.Background(), workflow, expr.Request{}, "breaker-1")
	var firstFlowErr *FlowError
	if !errors.As(firstErr, &firstFlowErr) || firstFlowErr.Code != "FLOW_UPSTREAM_HTTP_ERROR" {
		t.Fatalf("first call should fail upstream and open breaker, got %v", firstErr)
	}
	_, secondErr := engine.Execute(context.Background(), workflow, expr.Request{}, "breaker-2")
	var secondFlowErr *FlowError
	if !errors.As(secondErr, &secondFlowErr) || secondFlowErr.Code != "FLOW_CIRCUIT_OPEN" {
		t.Fatalf("second call should be rejected by open breaker, got %v", secondErr)
	}
	if client.Calls() != 1 {
		t.Fatalf("upstream calls while breaker open=%d, want 1", client.Calls())
	}
	time.Sleep(25 * time.Millisecond)
	got, err := engine.Execute(context.Background(), workflow, expr.Request{}, "breaker-3")
	if err != nil {
		t.Fatalf("half-open probe should recover: %v", err)
	}
	if got.Body != "recovered" || client.Calls() != 2 {
		t.Fatalf("unexpected half-open result=%#v calls=%d", got, client.Calls())
	}
}

func TestGlobalCallConcurrencyBudgetIsSharedAcrossWorkflows(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var active atomic.Int32
	var maximum atomic.Int32
	client := &scriptedHTTPDoer{do: func(_ int, _ httpclient.Request) (httpclient.Result, error) {
		n := active.Add(1)
		for {
			old := maximum.Load()
			if n <= old || maximum.CompareAndSwap(old, n) {
				break
			}
		}
		entered <- struct{}{}
		<-release
		active.Add(-1)
		return httpclient.Result{Status: http.StatusOK}, nil
	}}
	engine, err := NewWithOptions(map[string]ir.Dependency{"dep": {BaseURL: "http://dep.local"}}, client, Options{MaxConcurrentCalls: 1})
	if err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{Steps: []ir.Step{{ID: "call", Kind: ir.StepCall, Call: &ir.Call{Dependency: "dep", Method: "GET", Path: "/"}}}}
	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func(i int) {
			defer wg.Done()
			if _, execErr := engine.Execute(context.Background(), workflow, expr.Request{}, "budget"); execErr != nil {
				t.Errorf("execute %d: %v", i, execErr)
			}
		}(i)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first call did not start")
	}
	select {
	case <-entered:
		t.Fatal("second call bypassed the global concurrency budget")
	case <-time.After(30 * time.Millisecond):
	}
	release <- struct{}{}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("second call did not start after the first released its slot")
	}
	release <- struct{}{}
	wg.Wait()
	if got := maximum.Load(); got != 1 {
		t.Fatalf("max concurrent calls=%d, want 1", got)
	}
}

func TestRetryAndIdempotencyHeaderThroughHTTPServer(t *testing.T) {
	var calls atomic.Int32
	var keysMu sync.Mutex
	var keys []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keysMu.Lock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		keysMu.Unlock()
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer upstream.Close()
	engine := New(map[string]ir.Dependency{"payments": {BaseURL: upstream.URL}}, nil)
	workflow := ir.Workflow{Timeout: time.Second, Steps: []ir.Step{{ID: "payment", Kind: ir.StepCall, Call: &ir.Call{
		Dependency: "payments", Method: "POST", Path: "/payments", IdempotencyKey: "stable-key",
		Retry: &ir.RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RetryOnStatuses: []int{502}},
	}}}, Response: ir.Response{Body: "${steps.payment.body}"}}
	got, err := engine.Execute(context.Background(), workflow, expr.Request{}, "http-integration")
	if err != nil {
		t.Fatal(err)
	}
	if got.Body.(map[string]any)["accepted"] != true {
		t.Fatalf("unexpected response: %#v", got.Body)
	}
	keysMu.Lock()
	defer keysMu.Unlock()
	if len(keys) != 2 || keys[0] != "stable-key" || keys[1] != "stable-key" {
		t.Fatalf("unexpected idempotency headers: %#v", keys)
	}
}

func TestCompiledWorkflowExecutesRetryPolicyEndToEnd(t *testing.T) {
	var calls atomic.Int32
	var keysMu sync.Mutex
	var keys []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keysMu.Lock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		keysMu.Unlock()
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"paymentId":"p-1"}`))
	}))
	defer upstream.Close()

	cfg := &config.Config{
		APIVersion: config.APIVersion,
		Service:    config.ServiceConfig{Name: "payments"},
		Runtime:    config.RuntimeConfig{MaxConcurrentCalls: 4},
		Dependencies: map[string]config.DependencyConfig{
			"payment": {BaseURL: upstream.URL, Timeout: "1s", CircuitBreaker: &config.CircuitBreakerConfig{FailureThreshold: 3, OpenDuration: "1s"}},
		},
		Endpoints: []config.Endpoint{{Method: "POST", Path: "/payments", Response: &config.ResponseSpec{Status: http.StatusCreated, Body: "${steps.create.body}"}, Steps: []config.Step{{
			ID: "create", Call: &config.CallSpec{
				Dependency: "payment", Method: "POST", Path: "/payments", IdempotencyKey: "${request.header.Idempotency-Key}",
				Retry: &config.RetryConfig{MaxAttempts: 2, InitialBackoff: "1ms", MaxBackoff: "1ms", RetryOn: []int{503}},
			},
		}}}},
	}
	program, err := compiler.Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := NewWithOptions(program.Dependencies, nil, Options{MaxConcurrentCalls: program.Runtime.MaxConcurrentCalls})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := program.Endpoints[0]
	got, err := engine.Execute(context.Background(), endpoint.Workflow, expr.Request{Headers: map[string]string{"Idempotency-Key": "pay-ord-77"}}, "compiled-retry")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != http.StatusCreated || got.Body.(map[string]any)["paymentId"] != "p-1" {
		t.Fatalf("unexpected compiled workflow result: %#v", got)
	}
	keysMu.Lock()
	defer keysMu.Unlock()
	if len(keys) != 2 || keys[0] != "pay-ord-77" || keys[1] != keys[0] {
		t.Fatalf("compiled workflow changed idempotency key across attempts: %#v", keys)
	}
}

func TestRetryOnErrorsDoesNotRetryUnclassifiedClientErrors(t *testing.T) {
	client := &scriptedHTTPDoer{do: func(call int, _ httpclient.Request) (httpclient.Result, error) {
		if call == 1 {
			return httpclient.Result{}, errors.New("local request construction failure")
		}
		return httpclient.Result{Status: http.StatusOK}, nil
	}}
	engine := New(map[string]ir.Dependency{"catalog": {BaseURL: "http://catalog.local"}}, client)
	workflow := ir.Workflow{Steps: []ir.Step{{ID: "catalog", Kind: ir.StepCall, Call: &ir.Call{
		Dependency: "catalog", Method: "GET", Path: "/items",
		Retry: &ir.RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, RetryOnErrors: true},
	}}}}
	_, err := engine.Execute(context.Background(), workflow, expr.Request{}, "retry-local-error")
	if err == nil {
		t.Fatal("expected local client error")
	}
	if client.Calls() != 1 {
		t.Fatalf("unclassified client error was retried %d times", client.Calls())
	}
}
