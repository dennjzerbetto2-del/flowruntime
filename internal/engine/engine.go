package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/httpclient"
	"github.com/flowruntime/flowruntime/internal/ir"
)

type Response struct {
	Status int
	Body   any
}

type Observer interface {
	StartWorkflow(context.Context, string, string) (context.Context, func(error))
	StartStep(context.Context, string, string, string, string) (context.Context, func(error))
	RecordUpstream(string, string, int, time.Duration, error)
	RecordCircuitBreakerState(string, string)
}

type noopObserver struct{}

func (noopObserver) StartWorkflow(ctx context.Context, _, _ string) (context.Context, func(error)) {
	return ctx, func(error) {}
}
func (noopObserver) StartStep(ctx context.Context, _, _, _, _ string) (context.Context, func(error)) {
	return ctx, func(error) {}
}
func (noopObserver) RecordUpstream(string, string, int, time.Duration, error) {}
func (noopObserver) RecordCircuitBreakerState(string, string)                 {}

type Options struct {
	MaxConcurrentCalls      int
	MaxConcurrentBranches   int
	MaxConcurrentRecoveries int
	Observer                Observer
	Store                   ExecutionStore
	WorkerID                string
	LeaseDuration           time.Duration
}

const (
	defaultMaxConcurrentCalls      = 256
	maxMaxConcurrentCalls          = 4096
	defaultMaxConcurrentBranches   = 64
	maxMaxConcurrentBranches       = 1024
	defaultMaxConcurrentRecoveries = 8
	maxMaxConcurrentRecoveries     = 256
)

type Engine struct {
	client                  HTTPDoer
	observer                Observer
	registry                map[ir.StepKind]StepExecutor
	callSlots               chan struct{}
	maxConcurrentBranches   int
	maxConcurrentRecoveries int
	store                   ExecutionStore
	workerID                string
	leaseDuration           time.Duration
	dependencyHash          string
	breakers                map[string]*circuitBreaker
	mu                      sync.RWMutex
	resumeLocksMu           sync.Mutex
	resumeLocks             map[string]*resumeLock
}

func New(dependencies map[string]ir.Dependency, client HTTPDoer) *Engine {
	e, _ := NewWithOptions(dependencies, client, Options{})
	return e
}

func NewWithOptions(dependencies map[string]ir.Dependency, client HTTPDoer, options Options) (*Engine, error) {
	if options.MaxConcurrentCalls == 0 {
		options.MaxConcurrentCalls = defaultMaxConcurrentCalls
	}
	if options.MaxConcurrentCalls < 1 || options.MaxConcurrentCalls > maxMaxConcurrentCalls {
		return nil, fmt.Errorf("max concurrent calls must be between 1 and %d", maxMaxConcurrentCalls)
	}
	if options.MaxConcurrentBranches == 0 {
		options.MaxConcurrentBranches = defaultMaxConcurrentBranches
	}
	if options.MaxConcurrentBranches < 1 || options.MaxConcurrentBranches > maxMaxConcurrentBranches {
		return nil, fmt.Errorf("max concurrent branches must be between 1 and %d", maxMaxConcurrentBranches)
	}
	if options.MaxConcurrentRecoveries == 0 {
		options.MaxConcurrentRecoveries = defaultMaxConcurrentRecoveries
	}
	if options.MaxConcurrentRecoveries < 1 || options.MaxConcurrentRecoveries > maxMaxConcurrentRecoveries {
		return nil, fmt.Errorf("max concurrent recoveries must be between 1 and %d", maxMaxConcurrentRecoveries)
	}
	if options.LeaseDuration == 0 {
		options.LeaseDuration = defaultExecutionLeaseDuration
	}
	if options.LeaseDuration < time.Second {
		return nil, fmt.Errorf("execution lease duration must be at least 1s")
	}
	workerID := strings.TrimSpace(options.WorkerID)
	if workerID == "" {
		var idErr error
		workerID, idErr = newWorkerID()
		if idErr != nil {
			return nil, fmt.Errorf("generate worker ID: %w", idErr)
		}
	}
	if client == nil {
		client = httpclient.New()
	}
	observer := options.Observer
	if observer == nil {
		observer = noopObserver{}
	}
	dependencyHash, err := fingerprintDependencies(dependencies)
	if err != nil {
		return nil, fmt.Errorf("dependency fingerprint error: %w", err)
	}
	e := &Engine{
		client: client, observer: observer, registry: make(map[ir.StepKind]StepExecutor),
		callSlots:               make(chan struct{}, options.MaxConcurrentCalls),
		maxConcurrentBranches:   options.MaxConcurrentBranches,
		maxConcurrentRecoveries: options.MaxConcurrentRecoveries,
		store:                   options.Store,
		resumeLocks:             make(map[string]*resumeLock),
		workerID:                workerID,
		leaseDuration:           options.LeaseDuration,
		dependencyHash:          dependencyHash,
		breakers:                make(map[string]*circuitBreaker),
	}
	for name, dep := range dependencies {
		if dep.CircuitBreaker != nil {
			policy := dep.CircuitBreaker
			e.breakers[name] = newCircuitBreaker(policy.FailureThreshold, policy.OpenDuration, policy.HalfOpenMaxCalls)
			observer.RecordCircuitBreakerState(name, "closed")
		}
	}
	_ = e.Register(transformExecutor{})
	_ = e.Register(callExecutor{dependencies: dependencies, client: client, callSlots: e.callSlots, breakers: e.breakers, observer: observer})
	_ = e.Register(parallelExecutor{engine: e})
	_ = e.Register(scriptExecutor{})
	return e, nil
}

// Register adds an executor for a step kind. Registration is intended for startup;
// replacing an existing kind is rejected to prevent accidental behavior changes.
func (e *Engine) Register(executor StepExecutor) error {
	if executor == nil {
		return fmt.Errorf("executor must not be nil")
	}
	kind := executor.Kind()
	if kind == "" {
		return fmt.Errorf("executor kind must not be empty")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, exists := e.registry[kind]; exists {
		return fmt.Errorf("executor for step kind %q already registered", kind)
	}
	e.registry[kind] = executor
	return nil
}

// Execute runs a DSL-independent workflow. The input workflow is immutable and may
// be reused concurrently by multiple requests.
func (e *Engine) Execute(parent context.Context, workflow ir.Workflow, request expr.Request, requestID string) (Response, error) {
	if e.store == nil {
		return e.executeFromState(parent, workflow, request, requestID, nil, nil)
	}
	if strings.TrimSpace(requestID) == "" {
		return Response{}, &FlowError{Code: "FLOW_EXECUTION_ID_REQUIRED", Message: "a non-empty request ID is required when execution persistence is enabled"}
	}
	hash, err := fingerprintWorkflow(workflow, e.dependencyHash)
	if err != nil {
		return Response{}, &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "workflow fingerprint could not be generated", Cause: err}
	}
	now := time.Now().UTC()
	record := ExecutionRecord{
		ID: requestID, WorkflowName: workflow.Name, WorkflowHash: hash, Status: ExecutionRunning,
		Request: request, Steps: make(map[string]expr.StepResult), Attempts: make(map[string]int), RetryAt: make(map[string]time.Time),
		CreatedAt: now, UpdatedAt: now,
	}
	var lease *ExecutionLease
	if coordinated, ok := e.store.(CoordinatedExecutionStore); ok {
		lease, err = coordinated.CreateAndClaim(parent, record, e.workerID, e.leaseDuration)
	} else {
		err = e.store.Create(parent, record)
	}
	if err != nil {
		return Response{}, &FlowError{Code: "FLOW_EXECUTION_STORE_ERROR", Message: "execution record could not be created or claimed", Cause: err}
	}
	executionCtx := parent
	release := func() {}
	if coordinated, ok := e.store.(CoordinatedExecutionStore); ok {
		executionCtx, release = e.startLease(parent, coordinated, *lease)
	}
	defer release()
	session := newCheckpointSession(e.store, record, lease)
	return e.executeFromState(executionCtx, workflow, request, requestID, session, nil)
}

// Resume continues an interrupted or failed execution from its last durable
// top-level step checkpoint. The workflow definition must match its saved hash.
func (e *Engine) Resume(ctx context.Context, workflow ir.Workflow, executionID string) (Response, error) {
	unlock := e.lockResume(executionID)
	defer unlock()
	if e.store == nil {
		return Response{}, &FlowError{Code: "FLOW_EXECUTION_STORE_DISABLED", Message: "execution persistence is not configured"}
	}
	record, err := e.store.Get(ctx, executionID)
	if err != nil {
		return Response{}, &FlowError{Code: "FLOW_EXECUTION_NOT_FOUND", Message: "execution record could not be loaded", Cause: err}
	}
	if record.WorkflowName != workflow.Name {
		return Response{}, &FlowError{Code: "FLOW_WORKFLOW_MISMATCH", Message: "execution belongs to a different workflow"}
	}
	hash, err := fingerprintWorkflow(workflow, e.dependencyHash)
	if err != nil {
		return Response{}, &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "workflow fingerprint could not be generated", Cause: err}
	}
	if record.WorkflowHash != hash {
		return Response{}, &FlowError{Code: "FLOW_WORKFLOW_VERSION_MISMATCH", Message: "workflow definition changed since the execution was checkpointed"}
	}
	if record.Status == ExecutionCompleted {
		if record.Result != nil {
			return Response{Status: record.Result.Status, Body: cloneJSONValue(record.Result.Body)}, nil
		}
		return Response{}, &FlowError{Code: "FLOW_EXECUTION_ALREADY_COMPLETED", Message: "completed execution has no persisted response"}
	}
	var lease *ExecutionLease
	var coordinated CoordinatedExecutionStore
	if candidate, ok := e.store.(CoordinatedExecutionStore); ok {
		coordinated = candidate
		claimed, claimErr := coordinated.Claim(ctx, executionID, e.workerID, e.leaseDuration)
		if claimErr != nil {
			if errors.Is(claimErr, ErrExecutionAlreadyCompleted) {
				return Response{}, &FlowError{Code: "FLOW_EXECUTION_ALREADY_COMPLETED", Message: "execution was completed by another worker", Cause: claimErr}
			}
			return Response{}, &FlowError{Code: "FLOW_EXECUTION_LEASE_UNAVAILABLE", Message: "execution is already owned by another worker or cannot be claimed", Cause: claimErr}
		}
		lease = &claimed
	}
	executionCtx := ctx
	release := func() {}
	if coordinated != nil {
		executionCtx, release = e.startLease(ctx, coordinated, *lease)
	}
	defer release()
	record.Status = ExecutionRunning
	record.Error = ""
	record.UpdatedAt = time.Now().UTC()
	var saveErr error
	if coordinated != nil {
		saveErr = coordinated.SaveWithLease(executionCtx, record, *lease)
	} else {
		saveErr = e.store.Save(executionCtx, record)
	}
	if saveErr != nil {
		return Response{}, &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "execution could not be marked as running", Cause: saveErr}
	}
	session := newCheckpointSession(e.store, record, lease)
	completed := make(map[string]bool, len(record.CompletedSteps))
	for _, stepID := range record.CompletedSteps {
		completed[stepID] = true
	}
	return e.executeFromState(executionCtx, workflow, record.Request, record.ID, session, completed)
}

// Recover resumes all running/interrupted records whose workflow name exists in
// the supplied registry. Failed records are intentionally left for explicit
// operator action through Resume.
func (e *Engine) Recover(ctx context.Context, workflows map[string]ir.Workflow) ([]RecoveryResult, error) {
	if e.store == nil {
		return nil, &FlowError{Code: "FLOW_EXECUTION_STORE_DISABLED", Message: "execution persistence is not configured"}
	}
	records, err := e.store.ListRecoverable(ctx)
	if err != nil {
		return nil, &FlowError{Code: "FLOW_EXECUTION_STORE_ERROR", Message: "recoverable executions could not be listed", Cause: err}
	}
	results := make([]RecoveryResult, len(records))
	type recoveryJob struct {
		index  int
		record ExecutionRecord
	}
	jobs := make(chan recoveryJob)
	workerCount := e.maxConcurrentRecoveries
	if workerCount > len(records) {
		workerCount = len(records)
	}
	var workers sync.WaitGroup
	for worker := 0; worker < workerCount; worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for job := range jobs {
				record := job.record
				if err := ctx.Err(); err != nil {
					results[job.index] = RecoveryResult{ExecutionID: record.ID, WorkflowName: record.WorkflowName, Err: err}
					continue
				}
				workflow, ok := workflows[record.WorkflowName]
				if !ok {
					results[job.index] = RecoveryResult{ExecutionID: record.ID, WorkflowName: record.WorkflowName, Err: fmt.Errorf("workflow %q is not registered", record.WorkflowName)}
					continue
				}
				_, resumeErr := e.Resume(ctx, workflow, record.ID)
				if errors.Is(resumeErr, ErrExecutionLeaseHeld) || errors.Is(resumeErr, ErrExecutionAlreadyCompleted) {
					continue
				}
				results[job.index] = RecoveryResult{ExecutionID: record.ID, WorkflowName: record.WorkflowName, Err: resumeErr}
			}
		}()
	}
	for index, record := range records {
		jobs <- recoveryJob{index: index, record: record}
	}
	close(jobs)
	workers.Wait()
	filtered := make([]RecoveryResult, 0, len(results))
	for _, result := range results {
		if result.ExecutionID != "" {
			filtered = append(filtered, result)
		}
	}
	return filtered, nil
}

type resumeLock struct {
	mu   sync.Mutex
	refs int
}

func (e *Engine) lockResume(executionID string) func() {
	e.resumeLocksMu.Lock()
	lock := e.resumeLocks[executionID]
	if lock == nil {
		lock = &resumeLock{}
		e.resumeLocks[executionID] = lock
	}
	lock.refs++
	e.resumeLocksMu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		e.resumeLocksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(e.resumeLocks, executionID)
		}
		e.resumeLocksMu.Unlock()
	}
}

type RecoveryResult struct {
	ExecutionID  string
	WorkflowName string
	Err          error
}

func (e *Engine) executeFromState(parent context.Context, workflow ir.Workflow, request expr.Request, requestID string, session *checkpointSession, completed map[string]bool) (response Response, retErr error) {
	timeout := workflow.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	ctx, finish := e.observer.StartWorkflow(ctx, workflow.Name, requestID)
	defer func() { finish(retErr) }()
	ec := &ExecutionContext{
		Context: ctx, RequestID: requestID, WorkflowName: workflow.Name, Request: request,
		Steps:         make(map[string]expr.StepResult, len(workflow.Steps)),
		ParallelSlots: make(chan struct{}, e.maxConcurrentBranches),
	}
	if session != nil {
		record := session.snapshot()
		ec.Steps = cloneStepResults(record.Steps)
		ec.Attempts = record.Attempts
		ec.RetryAt = record.RetryAt
		ec.Durable = true
		ec.RecordAttempt = session.recordAttempt
		ec.RecordRetry = session.recordRetry
	}
	if session == nil {
		retErr = e.runSteps(ctx, ec, workflow.Steps)
	} else {
		retErr = e.runCheckpointedSteps(ctx, ec, workflow.Steps, completed, session)
	}
	if retErr != nil {
		if session != nil {
			status := ExecutionFailed
			if ctx.Err() != nil {
				status = ExecutionInterrupted
			}
			if saveErr := session.finish(status, retErr); saveErr != nil {
				if errors.Is(saveErr, ErrExecutionLeaseLost) {
					retErr = &FlowError{Code: "FLOW_EXECUTION_LEASE_LOST", Message: "execution ownership was lost before the final checkpoint", Cause: saveErr}
				} else {
					retErr = &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "execution failed and its final state could not be saved", Cause: fmt.Errorf("execution error: %v; checkpoint error: %w", retErr, saveErr)}
				}
			}
		}
		return Response{}, retErr
	}
	if err := ctx.Err(); err != nil {
		retErr = contextFlowError("", contextCause(ctx))
		if session != nil {
			_ = session.finish(ExecutionInterrupted, retErr)
		}
		return Response{}, retErr
	}
	status := workflow.Response.Status
	if status == 0 {
		status = 200
	}
	body, err := expr.Resolve(workflow.Response.Body, ec.EvalContext())
	if err != nil {
		retErr = &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "response expression could not be resolved", Cause: err}
		if session != nil {
			_ = session.finish(ExecutionFailed, retErr)
		}
		return Response{}, retErr
	}
	result := Response{Status: status, Body: body}
	if session != nil {
		if err := session.complete(result); err != nil {
			if errors.Is(err, ErrExecutionLeaseLost) {
				retErr = &FlowError{Code: "FLOW_EXECUTION_LEASE_LOST", Message: "execution ownership was lost before the completion checkpoint", Cause: err}
			} else {
				retErr = &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "workflow completed but final checkpoint could not be saved", Cause: err}
			}
			return Response{}, retErr
		}
	}
	return result, nil
}

func (e *Engine) runCheckpointedSteps(ctx context.Context, ec *ExecutionContext, steps []ir.Step, completed map[string]bool, session *checkpointSession) error {
	for _, step := range steps {
		if completed[step.ID] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return contextFlowError(step.ID, contextCause(ctx))
		}
		if err := session.startStep(step.ID); err != nil {
			return &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "step start checkpoint could not be saved", Step: step.ID, Cause: err}
		}
		result, err := e.runStep(ctx, ec, step)
		if err != nil {
			return err
		}
		ec.Steps[step.ID] = result
		if err := session.completeStep(step, result); err != nil {
			return &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "step result checkpoint could not be saved", Step: step.ID, Cause: err}
		}
	}
	return nil
}

func (e *Engine) runSteps(ctx context.Context, ec *ExecutionContext, steps []ir.Step) error {
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return contextFlowError(step.ID, contextCause(ctx))
		}
		result, err := e.runStep(ctx, ec, step)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return contextFlowError(step.ID, contextCause(ctx))
		}
		ec.Steps[step.ID] = result
	}
	return nil
}

func (e *Engine) runStep(ctx context.Context, ec *ExecutionContext, step ir.Step) (result expr.StepResult, retErr error) {
	dependency := ""
	if step.Call != nil {
		dependency = step.Call.Dependency
	}
	stepCtx, finish := e.observer.StartStep(ctx, ec.WorkflowName, step.ID, string(step.Kind), dependency)
	defer func() { finish(retErr) }()

	if step.When != nil {
		if step.When.Expr == nil {
			retErr = &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "compiled CEL condition is missing", Step: step.ID}
			return expr.StepResult{}, retErr
		}
		value, err := step.When.Expr.Evaluate(ec.CELVariables())
		if err != nil {
			retErr = &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "CEL condition evaluation failed", Step: step.ID, Cause: err}
			return expr.StepResult{}, retErr
		}
		condition, ok := value.(bool)
		if !ok {
			retErr = &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "CEL condition did not return bool", Step: step.ID, Cause: fmt.Errorf("result type %T", value)}
			return expr.StepResult{}, retErr
		}
		if !condition {
			return expr.StepResult{Skipped: true}, nil
		}
	}

	e.mu.RLock()
	executor := e.registry[step.Kind]
	e.mu.RUnlock()
	if executor == nil {
		retErr = &FlowError{Code: "FLOW_UNSUPPORTED_STEP", Message: "no executor registered for step kind", Step: step.ID, Cause: fmt.Errorf("kind=%s", step.Kind)}
		return expr.StepResult{}, retErr
	}
	result, err := executor.Execute(stepCtx, ec, step)
	if err != nil {
		if stepCtx.Err() != nil {
			retErr = contextFlowError(step.ID, contextCause(stepCtx))
			return expr.StepResult{}, retErr
		}
		var flowErr *FlowError
		if errors.As(err, &flowErr) {
			retErr = err
			return expr.StepResult{}, retErr
		}
		retErr = &FlowError{Code: "FLOW_STEP_EXECUTION_ERROR", Message: "step executor failed", Step: step.ID, Cause: err}
		return expr.StepResult{}, retErr
	}
	return result, nil
}

func contextCause(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return ctx.Err()
}

func contextFlowError(stepID string, err error) *FlowError {
	if errors.Is(err, ErrExecutionLeaseLost) {
		return &FlowError{Code: "FLOW_EXECUTION_LEASE_LOST", Message: "execution ownership was lost to another worker", Step: stepID, Cause: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &FlowError{Code: "FLOW_EXECUTION_TIMEOUT", Message: "workflow deadline exceeded", Step: stepID, Cause: err}
	}
	return &FlowError{Code: "FLOW_EXECUTION_CANCELLED", Message: "workflow execution cancelled", Step: stepID, Cause: err}
}

func (ec *ExecutionContext) CELVariables() map[string]any {
	headers := make(map[string]any, len(ec.Request.Headers))
	for key, value := range ec.Request.Headers {
		headers[strings.ToLower(key)] = value
	}
	steps := make(map[string]any, len(ec.Steps))
	for id, result := range ec.Steps {
		steps[id] = map[string]any{
			"status":  result.Status,
			"headers": stringMapToAny(result.Headers),
			"body":    result.Body,
			"skipped": result.Skipped,
		}
	}
	return map[string]any{
		"request": map[string]any{
			"path":   ec.Request.Path,
			"query":  ec.Request.Query,
			"header": headers,
			"body":   ec.Request.Body,
		},
		"steps": steps,
	}
}

func stringMapToAny(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
