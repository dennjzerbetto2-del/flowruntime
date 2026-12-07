package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/security"
)

const (
	defaultParallelConcurrency = 8
	maxParallelConcurrency     = 32
	maxParallelDepth           = 4
)

type parallelExecutor struct{ engine *Engine }

func (parallelExecutor) Kind() ir.StepKind { return ir.StepParallel }

func (x parallelExecutor) Execute(ctx context.Context, ec *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	if step.Parallel == nil || len(step.Parallel.Steps) == 0 {
		return expr.StepResult{}, fmt.Errorf("parallel step %q has no branches", step.ID)
	}
	if ec.ParallelDepth >= maxParallelDepth {
		return expr.StepResult{}, &FlowError{Code: "FLOW_PARALLEL_DEPTH_EXCEEDED", Message: "maximum nested parallel depth exceeded", Step: step.ID}
	}
	parallel := step.Parallel
	if len(parallel.Steps) > 64 {
		return expr.StepResult{}, &FlowError{Code: "FLOW_CONFIG_ERROR", Message: "parallel group exceeds 64 branches", Step: step.ID}
	}
	for _, branch := range parallel.Steps {
		if branch.Kind == ir.StepScript {
			return expr.StepResult{}, &FlowError{Code: "FLOW_CONFIG_ERROR", Message: "script branches are not supported inside parallel groups", Step: step.ID, Cause: fmt.Errorf("branch %q has kind %q", branch.ID, branch.Kind)}
		}
	}

	policy := parallel.ErrorPolicy
	if policy == "" {
		policy = "fail-fast"
	}
	if policy != "fail-fast" && policy != "continue-on-error" {
		return expr.StepResult{}, &FlowError{Code: "FLOW_CONFIG_ERROR", Message: "unknown parallel error policy", Step: step.ID, Cause: fmt.Errorf("errorPolicy=%q", policy)}
	}

	var groupCtx context.Context
	var cancel context.CancelFunc
	if parallel.Timeout > 0 {
		groupCtx, cancel = context.WithTimeout(ctx, parallel.Timeout)
	} else {
		groupCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	limit := parallel.MaxConcurrency
	if limit <= 0 {
		limit = defaultParallelConcurrency
	}
	if limit > maxParallelConcurrency {
		return expr.StepResult{}, &FlowError{Code: "FLOW_CONFIG_ERROR", Message: "parallel maxConcurrency exceeds runtime limit", Step: step.ID}
	}
	if limit > len(parallel.Steps) {
		limit = len(parallel.Steps)
	}

	results := make([]expr.StepResult, len(parallel.Steps))
	errorsByBranch := make([]error, len(parallel.Steps))
	semaphore := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var cancelOnce sync.Once

	for i, branch := range parallel.Steps {
		if groupCtx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(index int, branch ir.Step) {
			defer wg.Done()
			select {
			case semaphore <- struct{}{}:
			case <-groupCtx.Done():
				errorsByBranch[index] = groupCtx.Err()
				return
			}
			defer func() { <-semaphore }()

			branchEC := &ExecutionContext{
				Context: groupCtx, RequestID: ec.RequestID, WorkflowName: ec.WorkflowName,
				Request: cloneRequest(ec.Request), Steps: cloneStepResults(ec.Steps),
				ParallelSlots: ec.ParallelSlots, ParallelDepth: ec.ParallelDepth + 1,
				Attempts: ec.Attempts, RetryAt: ec.RetryAt, RecordAttempt: ec.RecordAttempt,
				RecordRetry: ec.RecordRetry, Durable: ec.Durable,
			}

			// A nested group delegates its work to child branches and must not hold
			// a global leaf slot while waiting for them; doing so could deadlock
			// when every slot is occupied by a parent group.
			if branch.Kind != ir.StepParallel {
				if err := acquireParallelSlot(groupCtx, ec.ParallelSlots); err != nil {
					errorsByBranch[index] = err
					return
				}
				defer releaseParallelSlot(ec.ParallelSlots)
			}

			if err := x.engine.runSteps(groupCtx, branchEC, []ir.Step{branch}); err != nil {
				errorsByBranch[index] = err
				if policy == "fail-fast" {
					cancelOnce.Do(cancel)
				}
				return
			}
			results[index] = branchEC.Steps[branch.ID]
		}(i, branch)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return expr.StepResult{}, contextFlowError(step.ID, contextCause(ctx))
	}
	if err := groupCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return expr.StepResult{}, &FlowError{Code: "FLOW_PARALLEL_TIMEOUT", Message: "parallel group deadline exceeded", Step: step.ID, Cause: err}
		}
		if policy == "continue-on-error" {
			return expr.StepResult{}, contextFlowError(step.ID, contextCause(ctx))
		}
	}

	if policy == "fail-fast" {
		for i, err := range errorsByBranch {
			if err == nil || errors.Is(err, context.Canceled) {
				continue
			}
			return expr.StepResult{}, parallelBranchFlowError(parallel.Steps[i].ID, err)
		}
		for i, err := range errorsByBranch {
			if err != nil {
				return expr.StepResult{}, parallelBranchFlowError(parallel.Steps[i].ID, err)
			}
		}
	}

	branchBodies := make(map[string]any, len(parallel.Steps))
	partialFailure := false
	for i, branch := range parallel.Steps {
		result := results[i]
		branchBody := map[string]any{
			"status": result.Status, "headers": stringMapToAny(result.Headers),
			"body": result.Body, "skipped": result.Skipped,
		}
		if err := errorsByBranch[i]; err != nil {
			partialFailure = true
			errorInfo := parallelErrorInfo(err)
			branchBody["status"] = 500
			branchBody["body"] = nil
			branchBody["error"] = errorInfo
			result = expr.StepResult{Status: 500, Body: map[string]any{"error": errorInfo}}
		}
		ec.Steps[branch.ID] = result
		branchBodies[branch.ID] = branchBody
	}
	status := 200
	if partialFailure {
		status = 207 // Multi-Status: the group completed, but one or more branches failed.
	}
	return expr.StepResult{Status: status, Body: branchBodies}, nil
}

func acquireParallelSlot(ctx context.Context, slots chan struct{}) error {
	if slots == nil {
		return nil
	}
	select {
	case slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseParallelSlot(slots chan struct{}) {
	if slots != nil {
		<-slots
	}
}

func parallelBranchFlowError(stepID string, err error) *FlowError {
	// A nesting-depth violation is a runtime limit, not an ordinary branch
	// failure. Preserve its stable error code while it unwinds through parent
	// parallel groups instead of replacing it with a generic execution error.
	if depthErr := findFlowErrorCode(err, "FLOW_PARALLEL_DEPTH_EXCEEDED"); depthErr != nil {
		return depthErr
	}

	dependency := ""
	var branchFlowErr *FlowError
	if errors.As(err, &branchFlowErr) {
		dependency = branchFlowErr.Dependency
	}
	return &FlowError{
		Code: "FLOW_PARALLEL_EXECUTION_ERROR", Message: "parallel branch failed", Step: stepID,
		Dependency: dependency, Cause: fmt.Errorf("branch %q: %w", stepID, err),
	}
}

func findFlowErrorCode(err error, code string) *FlowError {
	for err != nil {
		if flowErr, ok := err.(*FlowError); ok && flowErr.Code == code {
			return flowErr
		}
		err = errors.Unwrap(err)
	}
	return nil
}

func parallelErrorInfo(err error) map[string]any {
	code := "FLOW_PARALLEL_BRANCH_ERROR"
	message := err.Error()
	var flowErr *FlowError
	if errors.As(err, &flowErr) {
		code = flowErr.Code
		message = security.RedactText(flowErr.Message)
	}
	return map[string]any{"code": code, "message": message}
}

func cloneStepResults(in map[string]expr.StepResult) map[string]expr.StepResult {
	out := make(map[string]expr.StepResult, len(in))
	for key, value := range in {
		out[key] = expr.StepResult{
			Status: value.Status, Headers: cloneStringMap(value.Headers),
			Body: cloneJSONValue(value.Body), Skipped: value.Skipped,
		}
	}
	return out
}

func cloneRequest(in expr.Request) expr.Request {
	return expr.Request{
		Path: cloneAnyMap(in.Path), Query: cloneAnyMap(in.Query),
		Headers: cloneStringMap(in.Headers), Body: cloneJSONValue(in.Body),
	}
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = cloneJSONValue(value)
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneJSONValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneAnyMap(v)
	case map[string]string:
		return cloneStringMap(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneJSONValue(item)
		}
		return out
	case []string:
		return append([]string(nil), v...)
	default:
		return value
	}
}
