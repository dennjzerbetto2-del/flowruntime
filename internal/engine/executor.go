package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"net/url"
	"strings"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/httpclient"
	"github.com/flowruntime/flowruntime/internal/ir"
)

// HTTPDoer is the only transport capability required by the engine.
type HTTPDoer interface {
	Do(context.Context, httpclient.Request) (httpclient.Result, error)
}

// StepExecutor executes one IR step. Implementations must be safe for concurrent
// use: the same executor instance may serve many HTTP requests simultaneously.
// They must also honor context cancellation; a parallel join waits for every
// branch executor to return and cannot forcibly stop a non-cooperative executor.
type StepExecutor interface {
	Kind() ir.StepKind
	Execute(context.Context, *ExecutionContext, ir.Step) (expr.StepResult, error)
}

type transformExecutor struct{}

func (transformExecutor) Kind() ir.StepKind { return ir.StepTransform }
func (transformExecutor) Execute(_ context.Context, ec *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	if step.Transform == nil {
		return expr.StepResult{}, fmt.Errorf("transform step %q has no transform payload", step.ID)
	}
	value, err := expr.Resolve(step.Transform.Value, ec.EvalContext())
	if err != nil {
		return expr.StepResult{}, &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "transform expression could not be resolved", Step: step.ID, Cause: err}
	}
	return expr.StepResult{Status: 200, Body: value}, nil
}

type callExecutor struct {
	dependencies map[string]ir.Dependency
	client       HTTPDoer
	callSlots    chan struct{}
	breakers     map[string]*circuitBreaker
	observer     Observer
}

func (callExecutor) Kind() ir.StepKind { return ir.StepCall }
func (x callExecutor) Execute(ctx context.Context, ec *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	if step.Call == nil {
		return expr.StepResult{}, fmt.Errorf("call step %q has no call payload", step.ID)
	}
	call := step.Call
	dep, ok := x.dependencies[call.Dependency]
	if !ok {
		return expr.StepResult{}, &FlowError{Code: "FLOW_CONFIG_ERROR", Message: "unknown dependency", Step: step.ID, Dependency: call.Dependency}
	}
	pathValue, err := expr.Resolve(call.Path, ec.EvalContext())
	if err != nil {
		return expr.StepResult{}, &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "upstream path could not be resolved", Step: step.ID, Dependency: call.Dependency, Cause: err}
	}
	path, ok := pathValue.(string)
	if !ok || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return expr.StepResult{}, &FlowError{Code: "FLOW_INVALID_UPSTREAM_PATH", Message: "resolved path must be an absolute path on the configured dependency", Step: step.ID, Dependency: call.Dependency}
	}
	base, err := url.Parse(dep.BaseURL)
	if err != nil || base.Scheme == "" || base.Host == "" || base.RawQuery != "" || base.Fragment != "" {
		return expr.StepResult{}, &FlowError{Code: "FLOW_CONFIG_ERROR", Message: "invalid dependency URL", Step: step.ID, Dependency: call.Dependency, Cause: err}
	}
	relative, err := url.Parse(path)
	if err != nil || relative.IsAbs() || relative.Host != "" || relative.RawQuery != "" || relative.ForceQuery || relative.Fragment != "" || strings.Contains(path, "#") {
		return expr.StepResult{}, &FlowError{Code: "FLOW_INVALID_UPSTREAM_PATH", Message: "call.path must be a relative path without host, query or fragment", Step: step.ID, Dependency: call.Dependency, Cause: err}
	}
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + path
	target.RawPath = ""
	queryValue, err := expr.Resolve(call.Query, ec.EvalContext())
	if err != nil {
		return expr.StepResult{}, &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "query could not be resolved", Step: step.ID, Dependency: call.Dependency, Cause: err}
	}
	query := url.Values{}
	if values, ok := queryValue.(map[string]any); ok {
		for key, value := range values {
			addQueryValue(query, key, value)
		}
	}
	headerValue, err := expr.Resolve(call.Headers, ec.EvalContext())
	if err != nil {
		return expr.StepResult{}, &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "headers could not be resolved", Step: step.ID, Dependency: call.Dependency, Cause: err}
	}
	headers := map[string]string{}
	if values, ok := headerValue.(map[string]any); ok {
		for key, value := range values {
			headers[key] = fmt.Sprint(value)
		}
	}
	// Correlation and idempotency are runtime-owned and cannot be overwritten by workflow data.
	setRuntimeHeader(headers, "X-Request-ID", ec.RequestID)
	if call.IdempotencyKey != nil {
		keyValue, resolveErr := expr.Resolve(call.IdempotencyKey, ec.EvalContext())
		if resolveErr != nil {
			return expr.StepResult{}, &FlowError{Code: "FLOW_IDEMPOTENCY_KEY_INVALID", Message: "idempotency key could not be resolved", Step: step.ID, Dependency: call.Dependency, Cause: resolveErr}
		}
		key, ok := keyValue.(string)
		key = strings.TrimSpace(key)
		if !ok || key == "" || len(key) > 256 || strings.ContainsAny(key, "\r\n") {
			return expr.StepResult{}, &FlowError{Code: "FLOW_IDEMPOTENCY_KEY_INVALID", Message: "idempotency key must resolve to a non-empty string of at most 256 characters", Step: step.ID, Dependency: call.Dependency}
		}
		setRuntimeHeader(headers, "Idempotency-Key", key)
	}
	if ec.Durable && !isIdempotentHTTPMethod(call.Method) && runtimeHeaderValue(headers, "Idempotency-Key") == "" {
		sum := sha256.Sum256([]byte(ec.RequestID + ":" + step.ID))
		setRuntimeHeader(headers, "Idempotency-Key", "flow-"+hex.EncodeToString(sum[:16]))
	}
	if call.Retry != nil && call.Retry.MaxAttempts > 1 && !isIdempotentHTTPMethod(call.Method) && runtimeHeaderValue(headers, "Idempotency-Key") == "" {
		return expr.StepResult{}, &FlowError{Code: "FLOW_CONFIG_ERROR", Message: "non-idempotent call retries require an idempotency key", Step: step.ID, Dependency: call.Dependency}
	}
	body, err := expr.Resolve(call.Body, ec.EvalContext())
	if err != nil {
		return expr.StepResult{}, &FlowError{Code: "FLOW_EXPRESSION_ERROR", Message: "body could not be resolved", Step: step.ID, Dependency: call.Dependency, Cause: err}
	}

	dependencyTimeout := dep.Timeout
	if dependencyTimeout <= 0 {
		dependencyTimeout = 5 * time.Second
	}
	dependencyCtx, cancel := context.WithTimeout(ctx, dependencyTimeout)
	defer cancel()

	maxAttempts := 1
	if call.Retry != nil && call.Retry.MaxAttempts > 1 {
		if call.Retry.MaxAttempts > 5 {
			return expr.StepResult{}, &FlowError{Code: "FLOW_CONFIG_ERROR", Message: "retry maxAttempts exceeds runtime limit of 5", Step: step.ID, Dependency: call.Dependency}
		}
		maxAttempts = call.Retry.MaxAttempts
	}
	breaker := x.breakers[call.Dependency]
	var permit breakerPermit
	permitAcquired := false
	permitCompleted := false
	completeBreaker := func(outcome breakerOutcome) {
		if breaker != nil && permitAcquired && !permitCompleted {
			breaker.complete(permit, outcome)
			permitCompleted = true
			x.observer.RecordCircuitBreakerState(call.Dependency, breaker.stateName())
		}
	}

	startAttempt := 1
	if ec.Attempts != nil && ec.Attempts[step.ID] > 0 {
		startAttempt = ec.Attempts[step.ID]
		if startAttempt > maxAttempts {
			startAttempt = maxAttempts
		}
	}
	if retryAt := ec.RetryAt[step.ID]; !retryAt.IsZero() && time.Now().Before(retryAt) {
		if waitErr := waitForRetry(dependencyCtx, time.Until(retryAt)); waitErr != nil {
			if ctx.Err() != nil {
				completeBreaker(breakerNeutral)
				return expr.StepResult{}, contextFlowError(step.ID, contextCause(ctx))
			}
			completeBreaker(breakerNeutral)
			return expr.StepResult{}, &FlowError{Code: "FLOW_UPSTREAM_TIMEOUT", Message: "dependency deadline exhausted during persisted retry backoff", Step: step.ID, Dependency: call.Dependency, Cause: waitErr, Attempts: startAttempt - 1}
		}
	}
	for attempt := startAttempt; attempt <= maxAttempts; attempt++ {
		if ec.RecordAttempt != nil {
			if checkpointErr := ec.RecordAttempt(step.ID, attempt); checkpointErr != nil {
				return expr.StepResult{}, &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "retry attempt checkpoint could not be saved", Step: step.ID, Dependency: call.Dependency, Cause: checkpointErr}
			}
		}
		if err := acquireCallSlot(dependencyCtx, x.callSlots); err != nil {
			if ctx.Err() != nil {
				completeBreaker(breakerNeutral)
				return expr.StepResult{}, contextFlowError(step.ID, contextCause(ctx))
			}
			completeBreaker(breakerNeutral)
			return expr.StepResult{}, &FlowError{Code: "FLOW_CONCURRENCY_TIMEOUT", Message: "global call concurrency budget wait exceeded the dependency deadline", Step: step.ID, Dependency: call.Dependency, Cause: err, Attempts: attempt - 1}
		}

		if breaker != nil && !permitAcquired {
			var allowErr error
			permit, allowErr = breaker.allow()
			if allowErr != nil {
				<-x.callSlots
				x.observer.RecordCircuitBreakerState(call.Dependency, breaker.stateName())
				return expr.StepResult{}, &FlowError{Code: "FLOW_CIRCUIT_OPEN", Message: "dependency circuit breaker is open", Step: step.ID, Dependency: call.Dependency, Cause: allowErr}
			}
			permitAcquired = true
			x.observer.RecordCircuitBreakerState(call.Dependency, breaker.stateName())
		}

		upstreamStarted := time.Now()
		result, requestErr := x.client.Do(dependencyCtx, httpclient.Request{
			Dependency: call.Dependency, Method: call.Method, URL: target.String(), Query: query, Headers: headers, Body: body,
		})
		status := result.Status
		x.observer.RecordUpstream(call.Dependency, call.Method, status, time.Since(upstreamStarted), requestErr)
		<-x.callSlots

		if requestErr != nil {
			if dependencyCtx.Err() != nil {
				if ctx.Err() != nil {
					completeBreaker(breakerNeutral)
					return expr.StepResult{}, contextFlowError(step.ID, contextCause(ctx))
				}
				completeBreaker(breakerFailure)
				return expr.StepResult{}, &FlowError{Code: "FLOW_UPSTREAM_TIMEOUT", Message: "upstream request exceeded dependency timeout", Step: step.ID, Dependency: call.Dependency, Cause: requestErr, Attempts: attempt}
			}
			var transportErr *httpclient.TransportError
			retryable := errors.As(requestErr, &transportErr) && call.Retry != nil && call.Retry.RetryOnErrors
			if retryable && attempt < maxAttempts {
				delay := retryDelay(call.Retry, attempt)
				if ec.RecordRetry != nil {
					if checkpointErr := ec.RecordRetry(step.ID, attempt+1, time.Now().Add(delay)); checkpointErr != nil {
						completeBreaker(breakerNeutral)
						return expr.StepResult{}, &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "retry schedule checkpoint could not be saved", Step: step.ID, Dependency: call.Dependency, Cause: checkpointErr}
					}
				}
				if waitErr := waitForRetry(dependencyCtx, delay); waitErr == nil {
					continue
				} else if ctx.Err() != nil {
					completeBreaker(breakerNeutral)
					return expr.StepResult{}, contextFlowError(step.ID, contextCause(ctx))
				} else {
					completeBreaker(breakerFailure)
					return expr.StepResult{}, &FlowError{Code: "FLOW_UPSTREAM_TIMEOUT", Message: "dependency deadline exhausted during retry backoff", Step: step.ID, Dependency: call.Dependency, Cause: waitErr, Attempts: attempt}
				}
			}
			if errors.As(requestErr, &transportErr) {
				completeBreaker(breakerFailure)
			} else {
				completeBreaker(breakerNeutral)
			}
			code := "FLOW_UPSTREAM_ERROR"
			return expr.StepResult{}, &FlowError{Code: code, Message: "upstream request failed", Step: step.ID, Dependency: call.Dependency, Cause: requestErr, Attempts: attempt}
		}

		if result.Status >= 200 && result.Status < 300 {
			completeBreaker(breakerSuccess)
			return expr.StepResult{Status: result.Status, Headers: result.Headers, Body: result.Body}, nil
		}
		if shouldRetryStatus(call.Retry, result.Status) && attempt < maxAttempts {
			delay := retryDelay(call.Retry, attempt)
			if ec.RecordRetry != nil {
				if checkpointErr := ec.RecordRetry(step.ID, attempt+1, time.Now().Add(delay)); checkpointErr != nil {
					completeBreaker(breakerNeutral)
					return expr.StepResult{}, &FlowError{Code: "FLOW_CHECKPOINT_ERROR", Message: "retry schedule checkpoint could not be saved", Step: step.ID, Dependency: call.Dependency, Cause: checkpointErr}
				}
			}
			if waitErr := waitForRetry(dependencyCtx, delay); waitErr == nil {
				continue
			} else if ctx.Err() != nil {
				completeBreaker(breakerNeutral)
				return expr.StepResult{}, contextFlowError(step.ID, contextCause(ctx))
			} else {
				completeBreaker(breakerFailure)
				return expr.StepResult{}, &FlowError{Code: "FLOW_UPSTREAM_TIMEOUT", Message: "dependency deadline exhausted during retry backoff", Step: step.ID, Dependency: call.Dependency, Cause: waitErr, HTTPStatus: result.Status, Attempts: attempt}
			}
		}
		if result.Status >= 500 {
			completeBreaker(breakerFailure)
		} else {
			completeBreaker(breakerNeutral)
		}
		return expr.StepResult{}, &FlowError{Code: "FLOW_UPSTREAM_HTTP_ERROR", Message: fmt.Sprintf("upstream returned HTTP %d", result.Status), Step: step.ID, Dependency: call.Dependency, HTTPStatus: result.Status, Attempts: attempt}
	}
	completeBreaker(breakerNeutral)
	return expr.StepResult{}, &FlowError{Code: "FLOW_UPSTREAM_ERROR", Message: "upstream request failed without a result", Step: step.ID, Dependency: call.Dependency}
}

func runtimeHeaderValue(headers map[string]string, name string) string {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

func setRuntimeHeader(headers map[string]string, name, value string) {
	for key := range headers {
		if strings.EqualFold(key, name) {
			delete(headers, key)
		}
	}
	headers[name] = value
}

func acquireCallSlot(ctx context.Context, slots chan struct{}) error {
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

func retryDelay(policy *ir.RetryPolicy, attempt int) time.Duration {
	if policy == nil {
		return 0
	}
	delay := policy.InitialBackoff
	if delay <= 0 {
		delay = 100 * time.Millisecond
	}
	maximum := policy.MaxBackoff
	if maximum <= 0 {
		maximum = 2 * time.Second
	}
	for i := 1; i < attempt; i++ {
		if delay >= maximum/2 {
			delay = maximum
			break
		}
		delay *= 2
	}
	if delay > maximum {
		delay = maximum
	}
	jitter := policy.Jitter
	if jitter < 0 {
		jitter = 0
	} else if jitter > 1 {
		jitter = 1
	}
	if jitter > 0 {
		factor := 1 - jitter + rand.Float64()*2*jitter
		delay = time.Duration(float64(delay) * factor)
	}
	if delay < 0 {
		return 0
	}
	return delay
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func shouldRetryStatus(policy *ir.RetryPolicy, status int) bool {
	if policy == nil {
		return false
	}
	for _, candidate := range policy.RetryOnStatuses {
		if candidate == status {
			return true
		}
	}
	return false
}

func isIdempotentHTTPMethod(method string) bool {
	switch strings.ToUpper(method) {
	case "GET", "HEAD", "OPTIONS", "PUT", "DELETE":
		return true
	default:
		return false
	}
}

func addQueryValue(dst url.Values, key string, value any) {
	switch values := value.(type) {
	case []any:
		for _, item := range values {
			dst.Add(key, fmt.Sprint(item))
		}
	case []string:
		for _, item := range values {
			dst.Add(key, item)
		}
	default:
		dst.Add(key, fmt.Sprint(value))
	}
}
