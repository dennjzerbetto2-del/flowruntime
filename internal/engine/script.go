package engine

import (
	"context"

	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
)

type scriptExecutor struct{}

func (scriptExecutor) Kind() ir.StepKind { return ir.StepScript }

func (scriptExecutor) Execute(ctx context.Context, ec *ExecutionContext, step ir.Step) (expr.StepResult, error) {
	if step.Script == nil || step.Script.Program == nil {
		return expr.StepResult{}, &FlowError{Code: "FLOW_SCRIPT_ERROR", Message: "compiled script program is missing", Step: step.ID}
	}
	input, err := expr.Resolve(step.Script.Input, ec.EvalContext())
	if err != nil {
		return expr.StepResult{}, &FlowError{Code: "FLOW_SCRIPT_INPUT_ERROR", Message: "script input could not be resolved", Step: step.ID, Cause: err}
	}
	output, err := step.Script.Program.Run(ctx, input)
	if err != nil {
		return expr.StepResult{}, &FlowError{Code: "FLOW_SCRIPT_ERROR", Message: "Starlark script execution failed", Step: step.ID, Cause: err}
	}
	return expr.StepResult{Status: 200, Body: output}, nil
}
