package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/celx"
	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
)

func TestSequentialCallsTransformAndReturn(t *testing.T) {
	customer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Request-ID") != "req-1" {
			t.Errorf("request id not propagated: %q", r.Header.Get("X-Request-ID"))
		}
		if r.URL.Path != "/customers/7" {
			t.Errorf("customer path=%s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "name": "Ada"})
	}))
	defer customer.Close()
	inventory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/products/9" {
			t.Errorf("inventory path=%s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 9, "available": true})
	}))
	defer inventory.Close()
	dependencies := map[string]ir.Dependency{
		"customer":  {BaseURL: customer.URL},
		"inventory": {BaseURL: inventory.URL},
	}
	workflow := ir.Workflow{Timeout: 2_000_000_000, Steps: []ir.Step{
		{ID: "customer", Kind: ir.StepCall, Call: &ir.Call{Dependency: "customer", Method: "GET", Path: "/customers/${request.body.customerId}"}},
		{ID: "product", Kind: ir.StepCall, Call: &ir.Call{Dependency: "inventory", Method: "GET", Path: "/products/${request.body.productId}"}},
		{ID: "summary", Kind: ir.StepTransform, Transform: &ir.Transform{Value: map[string]any{"orderId": "${request.path.id}", "customer": "${steps.customer.body}", "product": "${steps.product.body}"}}},
	}, Response: ir.Response{Status: 201, Body: "${steps.summary.body}"}}
	result, err := New(dependencies, nil).Execute(context.Background(), workflow, expr.Request{Path: map[string]any{"id": "ord-1"}, Body: map[string]any{"customerId": 7, "productId": 9}}, "req-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != 201 {
		t.Fatalf("status=%d", result.Status)
	}
	body := result.Body.(map[string]any)
	if body["orderId"] != "ord-1" {
		t.Fatalf("body=%#v", body)
	}
	customerBody := body["customer"].(map[string]any)
	if customerBody["name"] != "Ada" {
		t.Fatalf("customer=%#v", customerBody)
	}
}

type customExecutor struct{}

func (customExecutor) Kind() ir.StepKind { return "custom-test" }
func (customExecutor) Execute(_ context.Context, _ *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	return expr.StepResult{Status: 200, Body: map[string]any{"executed": step.ID, "payload": step.Payload}}, nil
}

func TestEngineCanRegisterDSLIndependentExecutor(t *testing.T) {
	e := New(nil, nil)
	if err := e.Register(customExecutor{}); err != nil {
		t.Fatal(err)
	}
	wf := ir.Workflow{Steps: []ir.Step{{ID: "native", Kind: "custom-test", Payload: map[string]any{"mode": "dry-run"}}}, Response: ir.Response{Status: 200, Body: "${steps.native.body}"}}
	got, err := e.Execute(context.Background(), wf, expr.Request{}, "r-2")
	if err != nil {
		t.Fatal(err)
	}
	body := got.Body.(map[string]any)
	if body["executed"] != "native" {
		t.Fatalf("body=%#v", got.Body)
	}
	if body["payload"].(map[string]any)["mode"] != "dry-run" {
		t.Fatalf("payload=%#v", body["payload"])
	}
}

type testCondition struct {
	value any
	err   error
}

func (c testCondition) Evaluate(map[string]any) (any, error) { return c.value, c.err }

type mockExecutor struct {
	active    atomic.Int32
	maxActive atomic.Int32
	delay     time.Duration
	started   chan struct{}
}

func (m *mockExecutor) Kind() ir.StepKind { return "mock" }
func (m *mockExecutor) Execute(ctx context.Context, _ *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	active := m.active.Add(1)
	defer m.active.Add(-1)
	for {
		max := m.maxActive.Load()
		if active <= max || m.maxActive.CompareAndSwap(max, active) {
			break
		}
	}
	if m.started != nil {
		select {
		case m.started <- struct{}{}:
		default:
		}
	}
	if m.delay > 0 {
		timer := time.NewTimer(m.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return expr.StepResult{}, ctx.Err()
		}
	}
	return expr.StepResult{Status: 200, Body: map[string]any{"value": step.ID}}, nil
}

func TestWhenFalseSkipsStep(t *testing.T) {
	e := New(nil, nil)
	mock := &mockExecutor{}
	if err := e.Register(mock); err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Steps:    []ir.Step{{ID: "optional", Kind: "mock", When: &ir.Condition{Source: "false", Expr: testCondition{value: false}}}},
		Response: ir.Response{Body: "${steps.optional.body}"},
	}
	got, err := e.Execute(context.Background(), workflow, expr.Request{}, "conditional-1")
	if err != nil {
		t.Fatal(err)
	}
	if mock.active.Load() != 0 {
		t.Fatal("executor ran even though when evaluated to false")
	}
	if got.Body != nil {
		t.Fatalf("skipped step body=%#v, want nil", got.Body)
	}
}

func TestParallelExecutorBoundsConcurrencyAndMergesResults(t *testing.T) {
	e := New(nil, nil)
	mock := &mockExecutor{delay: 35 * time.Millisecond}
	if err := e.Register(mock); err != nil {
		t.Fatal(err)
	}
	branches := []ir.Step{
		{ID: "a", Kind: "mock"}, {ID: "b", Kind: "mock"},
		{ID: "c", Kind: "mock"}, {ID: "d", Kind: "mock", When: &ir.Condition{Source: "false", Expr: testCondition{value: false}}},
	}
	workflow := ir.Workflow{
		Timeout: time.Second,
		Steps:   []ir.Step{{ID: "fanout", Kind: ir.StepParallel, Parallel: &ir.Parallel{MaxConcurrency: 2, Steps: branches}}},
		Response: ir.Response{Body: map[string]any{
			"flat":     "${steps.c.body.value}",
			"group":    "${steps.fanout.body.a.body.value}",
			"dSkipped": "${steps.fanout.body.d.skipped}",
		}},
	}
	got, err := e.Execute(context.Background(), workflow, expr.Request{}, "parallel-1")
	if err != nil {
		t.Fatal(err)
	}
	if max := mock.maxActive.Load(); max != 2 {
		t.Fatalf("max concurrent branches=%d, want 2", max)
	}
	body := got.Body.(map[string]any)
	if body["flat"] != "c" || body["group"] != "a" || body["dSkipped"] != true {
		t.Fatalf("parallel result not merged correctly: %#v", body)
	}
}

func TestNestedParallelSharesWorkflowBranchBudget(t *testing.T) {
	engine, err := NewWithOptions(nil, nil, Options{MaxConcurrentBranches: 2})
	if err != nil {
		t.Fatal(err)
	}
	mock := &mockExecutor{delay: 20 * time.Millisecond}
	if err := engine.Register(mock); err != nil {
		t.Fatal(err)
	}
	leaf := func(id string) ir.Step { return ir.Step{ID: id, Kind: "mock"} }
	inner := func(id string) ir.Step {
		return ir.Step{ID: id, Kind: ir.StepParallel, Parallel: &ir.Parallel{MaxConcurrency: 2, Steps: []ir.Step{leaf(id + "-a"), leaf(id + "-b")}}}
	}
	workflow := ir.Workflow{Timeout: 2 * time.Second, Steps: []ir.Step{{
		ID: "outer", Kind: ir.StepParallel,
		Parallel: &ir.Parallel{MaxConcurrency: 2, Steps: []ir.Step{inner("group-a"), inner("group-b")}},
	}}, Response: ir.Response{Body: "${steps.outer.body.group-a.body.group-a-a.body.value}"}}
	got, err := engine.Execute(context.Background(), workflow, expr.Request{}, "nested-budget")
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "group-a-a" {
		t.Fatalf("nested result=%#v", got.Body)
	}
	if maximum := mock.maxActive.Load(); maximum != 2 {
		t.Fatalf("maximum concurrent leaf branches=%d, want shared budget 2", maximum)
	}
}

func TestParallelRuntimeRejectsDepthBeyondLimit(t *testing.T) {
	step := ir.Step{ID: "leaf", Kind: ir.StepTransform, Transform: &ir.Transform{Value: true}}
	for i := 0; i < maxParallelDepth+1; i++ {
		step = ir.Step{ID: fmt.Sprintf("group-%d", i), Kind: ir.StepParallel, Parallel: &ir.Parallel{Steps: []ir.Step{step}}}
	}
	_, err := New(nil, nil).Execute(context.Background(), ir.Workflow{Steps: []ir.Step{step}}, expr.Request{}, "too-deep")
	var flowErr *FlowError
	if !errors.As(err, &flowErr) || flowErr.Code != "FLOW_PARALLEL_DEPTH_EXCEEDED" {
		t.Fatalf("expected nested parallel depth error, got %v", err)
	}
	if flowErr.Step != "group-0" {
		t.Fatalf("expected original depth-limit step group-0, got %q", flowErr.Step)
	}
}

type continueParallelExecutor struct{}

func (continueParallelExecutor) Kind() ir.StepKind { return "continue-parallel" }
func (continueParallelExecutor) Execute(_ context.Context, _ *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	if step.ID == "bad" {
		return expr.StepResult{}, &FlowError{Code: "TEST_BRANCH_FAILURE", Message: "branch failed"}
	}
	return expr.StepResult{Status: 200, Body: "completed"}, nil
}

func TestParallelContinueOnErrorReturnsPartialResults(t *testing.T) {
	engine := New(nil, nil)
	if err := engine.Register(continueParallelExecutor{}); err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Steps: []ir.Step{{ID: "fanout", Kind: ir.StepParallel, Parallel: &ir.Parallel{
			ErrorPolicy: "continue-on-error", MaxConcurrency: 2,
			Steps: []ir.Step{{ID: "bad", Kind: "continue-parallel"}, {ID: "good", Kind: "continue-parallel"}},
		}}},
		Response: ir.Response{Body: map[string]any{
			"groupStatus":  "${steps.fanout.status}",
			"failedStatus": "${steps.bad.status}",
			"errorCode":    "${steps.fanout.body.bad.error.code}",
			"goodBody":     "${steps.good.body}",
		}},
	}
	got, err := engine.Execute(context.Background(), workflow, expr.Request{}, "continue-on-error")
	if err != nil {
		t.Fatal(err)
	}
	body := got.Body.(map[string]any)
	if body["groupStatus"] != 207 || body["failedStatus"] != 500 || body["errorCode"] != "TEST_BRANCH_FAILURE" || body["goodBody"] != "completed" {
		t.Fatalf("unexpected partial result: %#v", body)
	}
}

func TestParallelFailureCancelsSiblingAndJoins(t *testing.T) {
	e := New(nil, nil)
	started := make(chan struct{}, 1)
	if err := e.Register(failingParallelExecutor{started: started}); err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{Timeout: time.Second, Steps: []ir.Step{{
		ID: "fanout", Kind: ir.StepParallel,
		Parallel: &ir.Parallel{MaxConcurrency: 2, Steps: []ir.Step{{ID: "bad", Kind: "parallel-failure"}, {ID: "slow", Kind: "parallel-failure"}}},
	}}}
	_, err := e.Execute(context.Background(), workflow, expr.Request{}, "parallel-2")
	var flowErr *FlowError
	if !errors.As(err, &flowErr) || flowErr.Code != "FLOW_PARALLEL_EXECUTION_ERROR" {
		t.Fatalf("expected parallel failure, got %v", err)
	}
}

type failingParallelExecutor struct{ started chan struct{} }

func (f failingParallelExecutor) Kind() ir.StepKind { return "parallel-failure" }
func (f failingParallelExecutor) Execute(ctx context.Context, _ *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	if step.ID == "slow" {
		f.started <- struct{}{}
		<-ctx.Done()
		return expr.StepResult{}, ctx.Err()
	}
	<-f.started
	return expr.StepResult{}, errors.New("deliberate branch failure")
}

func TestCELConditionUsesRequestAndPreviousStepResults(t *testing.T) {
	expression, err := celx.Compile(`request.body.enabled == true && steps.product.body.available == true`)
	if err != nil {
		t.Fatal(err)
	}
	e := New(nil, nil)
	mock := &mockExecutor{}
	if err := e.Register(mock); err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Steps: []ir.Step{
			{ID: "product", Kind: ir.StepTransform, Transform: &ir.Transform{Value: map[string]any{"available": true}}},
			{ID: "reserved", Kind: "mock", When: &ir.Condition{Source: `request.body.enabled == true && steps.product.body.available == true`, Expr: expression}},
		},
		Response: ir.Response{Body: "${steps.reserved.body.value}"},
	}
	got, err := e.Execute(context.Background(), workflow, expr.Request{Body: map[string]any{"enabled": true}}, "cel-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "reserved" {
		t.Fatalf("CEL condition result=%#v", got.Body)
	}
}

func TestCELFalseConditionSkipsExecutor(t *testing.T) {
	expression, err := celx.Compile(`request.body.enabled == true`)
	if err != nil {
		t.Fatal(err)
	}
	e := New(nil, nil)
	mock := &mockExecutor{}
	if err := e.Register(mock); err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Steps:    []ir.Step{{ID: "conditional", Kind: "mock", When: &ir.Condition{Source: `request.body.enabled == true`, Expr: expression}}},
		Response: ir.Response{Body: "${steps.conditional.body}"},
	}
	got, err := e.Execute(context.Background(), workflow, expr.Request{Body: map[string]any{"enabled": false}}, "cel-2")
	if err != nil {
		t.Fatal(err)
	}
	if mock.active.Load() != 0 {
		t.Fatal("executor ran for a false CEL condition")
	}
	if got.Body != nil {
		t.Fatalf("skipped result body=%#v, want nil", got.Body)
	}
}

type recordingObserver struct {
	workflowStarts int
	workflowErrors int
	stepStarts     int
	stepErrors     int
}

func (o *recordingObserver) StartWorkflow(ctx context.Context, _, _ string) (context.Context, func(error)) {
	o.workflowStarts++
	return ctx, func(err error) {
		if err != nil {
			o.workflowErrors++
		}
	}
}

func (o *recordingObserver) StartStep(ctx context.Context, _, _, _, _ string) (context.Context, func(error)) {
	o.stepStarts++
	return ctx, func(err error) {
		if err != nil {
			o.stepErrors++
		}
	}
}
func (*recordingObserver) RecordUpstream(string, string, int, time.Duration, error) {}
func (*recordingObserver) RecordCircuitBreakerState(string, string)                 {}

func TestObserverReceivesWorkflowAndStepLifecycle(t *testing.T) {
	observer := &recordingObserver{}
	eng, err := NewWithOptions(nil, nil, Options{Observer: observer})
	if err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Name:     "GET /observed",
		Steps:    []ir.Step{{ID: "mapping", Kind: ir.StepTransform, Transform: &ir.Transform{Value: map[string]any{"ok": true}}}},
		Response: ir.Response{Status: 200, Body: "${steps.mapping.body}"},
	}
	if _, err := eng.Execute(context.Background(), workflow, expr.Request{}, "req-observed"); err != nil {
		t.Fatal(err)
	}
	if observer.workflowStarts != 1 || observer.workflowErrors != 0 || observer.stepStarts != 1 || observer.stepErrors != 0 {
		t.Fatalf("unexpected observer counts: %#v", observer)
	}
}

func TestObserverReceivesStepAndWorkflowErrors(t *testing.T) {
	observer := &recordingObserver{}
	eng, err := NewWithOptions(nil, nil, Options{Observer: observer})
	if err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{Name: "GET /broken", Steps: []ir.Step{{ID: "missing", Kind: "not-registered"}}}
	if _, err := eng.Execute(context.Background(), workflow, expr.Request{}, "req-broken"); err == nil {
		t.Fatal("expected unsupported step error")
	}
	if observer.workflowErrors != 1 || observer.stepErrors != 1 {
		t.Fatalf("observer did not receive failure: %#v", observer)
	}
}
