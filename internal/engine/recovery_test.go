package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
)

type recoveryExecutor struct {
	firstCalls  atomic.Int32
	secondCalls atomic.Int32
}

func (x *recoveryExecutor) Kind() ir.StepKind { return "recovery-test" }
func (x *recoveryExecutor) Execute(_ context.Context, _ *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	switch step.ID {
	case "first":
		x.firstCalls.Add(1)
		return expr.StepResult{Status: 200, Body: map[string]any{"value": "saved"}}, nil
	case "second":
		if x.secondCalls.Add(1) == 1 {
			return expr.StepResult{}, errors.New("simulated transient failure")
		}
		return expr.StepResult{Status: 200, Body: map[string]any{"value": "recovered"}}, nil
	default:
		return expr.StepResult{}, errors.New("unexpected step")
	}
}

func TestEngineResumeSkipsCompletedSteps(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "executions"))
	if err != nil {
		t.Fatal(err)
	}
	eng, err := NewWithOptions(nil, nil, Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	executor := &recoveryExecutor{}
	if err := eng.Register(executor); err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Name: "resume-demo", Timeout: 5 * time.Second,
		Steps: []ir.Step{
			{ID: "first", Kind: "recovery-test"},
			{ID: "second", Kind: "recovery-test"},
		},
		Response: ir.Response{Status: 200, Body: "${steps.second.body}"},
	}
	if _, err := eng.Execute(context.Background(), workflow, expr.Request{}, "resume-1"); err == nil {
		t.Fatal("expected first execution to fail")
	}
	response, err := eng.Resume(context.Background(), workflow, "resume-1")
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != 200 {
		t.Fatalf("response status=%d", response.Status)
	}
	if got := executor.firstCalls.Load(); got != 1 {
		t.Fatalf("completed first step ran %d times, want 1", got)
	}
	if got := executor.secondCalls.Load(); got != 2 {
		t.Fatalf("second step ran %d times, want 2", got)
	}
	record, err := store.Get(context.Background(), "resume-1")
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != ExecutionCompleted {
		t.Fatalf("execution status=%q, want completed", record.Status)
	}
	if len(record.CompletedSteps) != 2 {
		t.Fatalf("completed steps=%v", record.CompletedSteps)
	}
	replayed, err := eng.Resume(context.Background(), workflow, "resume-1")
	if err != nil {
		t.Fatal(err)
	}
	if replayed.Status != response.Status {
		t.Fatalf("replayed response status=%d, want %d", replayed.Status, response.Status)
	}
}

func TestEngineRecoverResumesInterruptedExecution(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "executions"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Name: "startup-recovery",
		Steps: []ir.Step{
			{ID: "first", Kind: "recovery-test"},
			{ID: "second", Kind: "recovery-test"},
		},
		Response: ir.Response{Status: 200, Body: "${steps.second.body}"},
	}
	dependencyHash, err := fingerprintDependencies(nil)
	if err != nil {
		t.Fatal(err)
	}
	workflowHash, err := fingerprintWorkflow(workflow, dependencyHash)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.Create(context.Background(), ExecutionRecord{
		ID: "recover-1", WorkflowName: workflow.Name, WorkflowHash: workflowHash,
		Status: ExecutionRunning, Request: expr.Request{},
		Steps:          map[string]expr.StepResult{"first": {Status: 200, Body: map[string]any{"value": "saved"}}},
		CompletedSteps: []string{"first"}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	eng, err := NewWithOptions(nil, nil, Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	executor := &recoveryExecutor{}
	executor.secondCalls.Store(1) // the next invocation succeeds
	if err := eng.Register(executor); err != nil {
		t.Fatal(err)
	}
	results, err := eng.Recover(context.Background(), map[string]ir.Workflow{workflow.Name: workflow})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("recovery results=%+v", results)
	}
	if got := executor.firstCalls.Load(); got != 0 {
		t.Fatalf("already completed step executed %d times during recovery", got)
	}
	record, err := store.Get(context.Background(), "recover-1")
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != ExecutionCompleted {
		t.Fatalf("recovered status=%q, want completed", record.Status)
	}
}

func TestEngineRejectsResumeWithChangedWorkflow(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "executions"))
	if err != nil {
		t.Fatal(err)
	}
	eng, err := NewWithOptions(nil, nil, Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	executor := &recoveryExecutor{}
	if err := eng.Register(executor); err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{Name: "versioned", Steps: []ir.Step{{ID: "second", Kind: "recovery-test", Payload: map[string]any{"revision": 1}}}}
	if _, err := eng.Execute(context.Background(), workflow, expr.Request{}, "version-1"); err == nil {
		t.Fatal("expected first execution to fail")
	}
	changed := workflow
	changed.Steps = []ir.Step{{ID: "second", Kind: "recovery-test", Payload: map[string]any{"revision": 2}}}
	if _, err := eng.Resume(context.Background(), changed, "version-1"); err == nil {
		t.Fatal("expected workflow version mismatch")
	} else {
		var flowErr *FlowError
		if !errors.As(err, &flowErr) || flowErr.Code != "FLOW_WORKFLOW_VERSION_MISMATCH" {
			t.Fatalf("unexpected resume error: %v", err)
		}
	}
}

type cancelOnRetryStore struct {
	ExecutionStore
	cancel context.CancelFunc
	once   atomic.Bool
}

func (s *cancelOnRetryStore) Save(ctx context.Context, record ExecutionRecord) error {
	if err := s.ExecutionStore.Save(ctx, record); err != nil {
		return err
	}
	if len(record.RetryAt) > 0 && s.once.CompareAndSwap(false, true) {
		s.cancel()
	}
	return nil
}

func TestPersistentRetryResumesAtSavedAttemptWithStableIdempotencyKey(t *testing.T) {
	var calls atomic.Int32
	var firstKey atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			t.Error("durable POST call did not receive an idempotency key")
		}
		if calls.Add(1) == 1 {
			firstKey.Store(key)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		first, _ := firstKey.Load().(string)
		if key != first {
			t.Errorf("idempotency key changed across recovery: first=%q next=%q", first, key)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer server.Close()

	baseStore, err := NewFileStore(filepath.Join(t.TempDir(), "executions"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &cancelOnRetryStore{ExecutionStore: baseStore, cancel: cancel}
	eng, err := NewWithOptions(map[string]ir.Dependency{"upstream": {BaseURL: server.URL}}, nil, Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	workflow := ir.Workflow{
		Name: "durable-retry", Timeout: 5 * time.Second,
		Steps: []ir.Step{{ID: "create", Kind: ir.StepCall, Call: &ir.Call{
			Dependency: "upstream", Method: http.MethodPost, Path: "/items",
			Body:  map[string]any{"name": "sample"},
			Retry: &ir.RetryPolicy{MaxAttempts: 2, InitialBackoff: 150 * time.Millisecond, MaxBackoff: 150 * time.Millisecond, RetryOnStatuses: []int{http.StatusServiceUnavailable}},
		}}},
		Response: ir.Response{Status: 200, Body: "${steps.create.body}"},
	}
	if _, err := eng.Execute(ctx, workflow, expr.Request{}, "retry-1"); err == nil {
		t.Fatal("expected first execution to be interrupted during retry backoff")
	}
	record, err := baseStore.Get(context.Background(), "retry-1")
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != ExecutionInterrupted {
		t.Fatalf("status=%q, want interrupted", record.Status)
	}
	if record.Attempts["create"] != 2 || record.RetryAt["create"].IsZero() {
		t.Fatalf("retry checkpoint not persisted: attempts=%v retryAt=%v", record.Attempts, record.RetryAt)
	}

	response, err := eng.Resume(context.Background(), workflow, "retry-1")
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != 200 {
		t.Fatalf("response status=%d", response.Status)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("upstream calls=%d, want 2", got)
	}
}

func TestFileStoreListsOnlyRunningAndInterrupted(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "executions"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, status := range []ExecutionStatus{ExecutionRunning, ExecutionInterrupted, ExecutionFailed, ExecutionCompleted} {
		record := ExecutionRecord{ID: string(status), WorkflowName: "list", Status: status, CreatedAt: now, UpdatedAt: now}
		if err := store.Create(context.Background(), record); err != nil {
			t.Fatal(err)
		}
	}
	records, err := store.ListRecoverable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("recoverable records=%d, want 2", len(records))
	}
}
