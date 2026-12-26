// Package compiler converts the YAML-facing config model into the DSL-neutral IR.
package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/flowruntime/flowruntime/internal/celx"
	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/starlarkx"
)

const (
	defaultWorkflowTimeout   = 30 * time.Second
	defaultDependencyTimeout = 5 * time.Second
	defaultParallelTimeout   = 0 // bounded by the workflow deadline
	defaultParallelWorkers   = 8
	defaultConcurrentCalls   = 256
	defaultRetryAttempts     = 3
	defaultRetryInitial      = 100 * time.Millisecond
	defaultRetryMaximum      = 2 * time.Second
	defaultRetryJitter       = 0.2
)

// Compile validates and compiles a loaded configuration into an immutable IR program.
// CEL conditions are parsed, type-checked and compiled here, never on the request path.
func Compile(cfg *config.Config) (*ir.Program, error) {
	if cfg == nil {
		return nil, fmt.Errorf("compile: config must not be nil")
	}
	if err := config.Validate(cfg); err != nil {
		return nil, err
	}
	maxConcurrentCalls := cfg.Runtime.MaxConcurrentCalls
	if maxConcurrentCalls == 0 {
		maxConcurrentCalls = defaultConcurrentCalls
	}
	program := &ir.Program{
		Service:      cfg.Service.Name,
		Version:      cfg.Service.Version,
		Address:      cfg.Server.Address,
		Runtime:      ir.Runtime{MaxConcurrentCalls: maxConcurrentCalls, MaxConcurrentBranches: cfg.Runtime.MaxConcurrentBranches},
		Dependencies: make(map[string]ir.Dependency, len(cfg.Dependencies)),
		Endpoints:    make([]ir.Endpoint, 0, len(cfg.Endpoints)),
	}
	for name, dep := range cfg.Dependencies {
		timeout := defaultDependencyTimeout
		if dep.Timeout != "" {
			parsed, err := time.ParseDuration(dep.Timeout)
			if err != nil {
				return nil, fmt.Errorf("dependency %q timeout: %w", name, err)
			}
			timeout = parsed
		}
		compiledDependency := ir.Dependency{
			BaseURL: strings.TrimRight(dep.BaseURL, "/"), Timeout: timeout,
			AllowedCIDRs: append([]string(nil), dep.AllowedCIDRs...),
		}
		if dep.Auth != nil {
			compiledDependency.Auth = &ir.OAuth2Config{
				TokenURL: dep.Auth.TokenURL, ClientIDEnv: dep.Auth.ClientIDEnv,
				ClientSecretEnv: dep.Auth.ClientSecretEnv, Scopes: append([]string(nil), dep.Auth.Scopes...),
				Audience: dep.Auth.Audience, AllowedCIDRs: append([]string(nil), dep.Auth.AllowedCIDRs...), CAFile: dep.Auth.CAFile,
			}
		}
		if dep.TLS != nil {
			compiledDependency.TLS = &ir.TLSConfig{
				CAFile: dep.TLS.CAFile, CertFile: dep.TLS.CertFile,
				KeyFile: dep.TLS.KeyFile, ServerName: dep.TLS.ServerName,
			}
		}
		if dep.CircuitBreaker != nil {
			policy := &ir.CircuitBreakerPolicy{FailureThreshold: 5, OpenDuration: 10 * time.Second, HalfOpenMaxCalls: 1}
			if dep.CircuitBreaker.FailureThreshold > 0 {
				policy.FailureThreshold = dep.CircuitBreaker.FailureThreshold
			}
			if dep.CircuitBreaker.OpenDuration != "" {
				parsed, err := time.ParseDuration(dep.CircuitBreaker.OpenDuration)
				if err != nil {
					return nil, fmt.Errorf("dependency %q circuitBreaker.openDuration: %w", name, err)
				}
				policy.OpenDuration = parsed
			}
			if dep.CircuitBreaker.HalfOpenMaxCalls > 0 {
				policy.HalfOpenMaxCalls = dep.CircuitBreaker.HalfOpenMaxCalls
			}
			compiledDependency.CircuitBreaker = policy
		}
		program.Dependencies[name] = compiledDependency
	}
	for i, ep := range cfg.Endpoints {
		workflow, err := compileEndpoint(ep, i, cfg)
		if err != nil {
			return nil, fmt.Errorf("endpoint %d (%s %s): %w", i, ep.Method, ep.Path, err)
		}
		program.Endpoints = append(program.Endpoints, ir.Endpoint{Method: strings.ToUpper(ep.Method), Path: ep.Path, Workflow: workflow})
	}
	return program, nil
}

func compileEndpoint(ep config.Endpoint, endpointIndex int, cfg *config.Config) (ir.Workflow, error) {
	timeout := defaultWorkflowTimeout
	if ep.Timeout != "" {
		parsed, err := time.ParseDuration(ep.Timeout)
		if err != nil {
			return ir.Workflow{}, fmt.Errorf("invalid timeout: %w", err)
		}
		timeout = parsed
	}
	wf := ir.Workflow{Name: strings.ToUpper(ep.Method) + " " + ep.Path, Timeout: timeout}
	for stepIndex, step := range ep.Steps {
		if step.Return != nil {
			wf.Response = ir.Response{Status: step.Return.Status, Body: cloneJSON(step.Return.Body)}
			continue
		}
		stepPath := fmt.Sprintf("endpoints[%d].steps[%d]", endpointIndex, stepIndex)
		compiled, err := compileStep(step, stepPath, cfg)
		if err != nil {
			return ir.Workflow{}, fmt.Errorf("step %q: %w", step.ID, err)
		}
		wf.Steps = append(wf.Steps, compiled)
	}
	if ep.Response != nil {
		wf.Response = ir.Response{Status: ep.Response.Status, Body: cloneJSON(ep.Response.Body)}
	}
	return wf, nil
}

func compileStep(step config.Step, path string, cfg *config.Config) (ir.Step, error) {
	out := ir.Step{ID: step.ID}
	if strings.TrimSpace(step.When) != "" {
		compiled, err := celx.Compile(step.When)
		if err != nil {
			return ir.Step{}, cfg.LocateError(path+".when", fmt.Errorf("when: %w", err))
		}
		out.When = &ir.Condition{Source: strings.TrimSpace(step.When), Expr: compiled}
	}
	switch {
	case step.Call != nil:
		call := step.Call
		out.Kind = ir.StepCall
		// IdempotencyKey is an optional expression. Keep the IR field nil when the
		// DSL omits it: assigning an empty string to an interface would create a
		// non-nil interface containing "", which the executor correctly treats as
		// a configured (but invalid) idempotency key.
		var idempotencyKey any
		if strings.TrimSpace(call.IdempotencyKey) != "" {
			idempotencyKey = call.IdempotencyKey
		}
		compiledCall := &ir.Call{
			Dependency: call.Dependency, Method: strings.ToUpper(call.Method), Path: call.Path,
			IdempotencyKey: idempotencyKey,
			Query:          cloneJSON(call.Query), Headers: cloneJSON(call.Headers), Body: cloneJSON(call.Body),
		}
		if call.Retry != nil {
			policy := &ir.RetryPolicy{
				MaxAttempts: defaultRetryAttempts, InitialBackoff: defaultRetryInitial,
				MaxBackoff: defaultRetryMaximum, Jitter: defaultRetryJitter,
				RetryOnStatuses: append([]int(nil), call.Retry.RetryOn...), RetryOnErrors: call.Retry.RetryOnErrors,
			}
			if call.Retry.MaxAttempts > 0 {
				policy.MaxAttempts = call.Retry.MaxAttempts
			}
			if call.Retry.InitialBackoff != "" {
				parsed, err := time.ParseDuration(call.Retry.InitialBackoff)
				if err != nil {
					return ir.Step{}, fmt.Errorf("retry initialBackoff: %w", err)
				}
				policy.InitialBackoff = parsed
			}
			if call.Retry.MaxBackoff != "" {
				parsed, err := time.ParseDuration(call.Retry.MaxBackoff)
				if err != nil {
					return ir.Step{}, fmt.Errorf("retry maxBackoff: %w", err)
				}
				policy.MaxBackoff = parsed
			}
			if call.Retry.Jitter != nil {
				policy.Jitter = *call.Retry.Jitter
			}
			compiledCall.Retry = policy
		}
		out.Call = compiledCall
	case step.Transform != nil:
		out.Kind = ir.StepTransform
		out.Transform = &ir.Transform{Value: cloneJSON(step.Transform.Value)}
	case step.Parallel != nil:
		out.Kind = ir.StepParallel
		parallel := &ir.Parallel{Timeout: defaultParallelTimeout, MaxConcurrency: defaultParallelWorkers, ErrorPolicy: step.Parallel.ErrorPolicy}
		if step.Parallel.Timeout != "" {
			parsed, err := time.ParseDuration(step.Parallel.Timeout)
			if err != nil {
				return ir.Step{}, fmt.Errorf("parallel timeout: %w", err)
			}
			parallel.Timeout = parsed
		}
		if step.Parallel.MaxConcurrency > 0 {
			parallel.MaxConcurrency = step.Parallel.MaxConcurrency
		}
		if parallel.ErrorPolicy == "" {
			parallel.ErrorPolicy = "fail-fast"
		}
		parallel.Steps = make([]ir.Step, 0, len(step.Parallel.Steps))
		for childIndex, child := range step.Parallel.Steps {
			childPath := fmt.Sprintf("%s.parallel.steps[%d]", path, childIndex)
			compiled, err := compileStep(child, childPath, cfg)
			if err != nil {
				return ir.Step{}, fmt.Errorf("parallel branch %q: %w", child.ID, err)
			}
			parallel.Steps = append(parallel.Steps, compiled)
		}
		out.Parallel = parallel
	case step.Script != nil:
		resolvedPath, err := cfg.ResolveScriptPathAt(path+".script.file", step.Script.File)
		if err != nil {
			return ir.Step{}, cfg.LocateError(path+".script.file", err)
		}
		scriptFile, err := os.Open(resolvedPath)
		if err != nil {
			return ir.Step{}, cfg.LocateError(path+".script.file", fmt.Errorf("open script: %w", err))
		}
		source, readErr := io.ReadAll(io.LimitReader(scriptFile, starlarkx.MaxSourceBytes+1))
		closeErr := scriptFile.Close()
		if readErr != nil {
			return ir.Step{}, cfg.LocateError(path+".script.file", fmt.Errorf("read script: %w", readErr))
		}
		if closeErr != nil {
			return ir.Step{}, cfg.LocateError(path+".script.file", fmt.Errorf("close script: %w", closeErr))
		}
		program, err := starlarkx.Compile(step.Script.File, source)
		if err != nil {
			return ir.Step{}, cfg.LocateError(path+".script.file", err)
		}
		sourceHash := sha256.Sum256(source)
		out.Kind = ir.StepScript
		out.Script = &ir.Script{File: step.Script.File, SourceHash: hex.EncodeToString(sourceHash[:]), Input: cloneJSON(step.Script.Input), Program: program}
	default:
		return ir.Step{}, fmt.Errorf("unsupported or empty action")
	}
	return out, nil
}

// cloneJSON detaches the IR from mutable maps/slices owned by the YAML config.
// Values in the DSL are JSON-shaped; unknown scalar values are immutable values.
func cloneJSON(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = cloneJSON(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(v))
		for key, item := range v {
			out[key] = item
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneJSON(item)
		}
		return out
	case []string:
		return append([]string(nil), v...)
	default:
		return value
	}
}
