package engine

import (
	"context"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
)

type ExecutionContext struct {
	Context       context.Context
	RequestID     string
	WorkflowName  string
	Request       expr.Request
	Steps         map[string]expr.StepResult
	ParallelSlots chan struct{}
	ParallelDepth int

	// Attempts contains the last durably recorded attempt for each call step.
	// It is read-only during one execution; RecordAttempt persists updates.
	Attempts      map[string]int
	RetryAt       map[string]time.Time
	RecordAttempt func(stepID string, attempt int) error
	RecordRetry   func(stepID string, nextAttempt int, retryAt time.Time) error
	Durable       bool
}

func (ec *ExecutionContext) EvalContext() expr.Context {
	return expr.Context{Request: ec.Request, Steps: ec.Steps}
}
