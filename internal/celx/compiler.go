// Package celx compiles CEL conditions used by FlowRuntime.
// Expressions are compiled once at startup and evaluated against request-local data.
package celx

import (
	"fmt"
	"strings"

	"cel.dev/cel-go/cel"
	"github.com/flowruntime/flowruntime/internal/ir"
)

const (
	maxExpressionLength = 2048
	maxEvaluationCost   = uint64(10000)
)

type compiledExpression struct {
	source  string
	program cel.Program
}

// Compile performs CEL parsing, type checking and program construction at startup.
// The only declared variables are request and steps; no host functions are added.
func Compile(source string) (ir.Expression, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, fmt.Errorf("CEL condition must not be empty")
	}
	if len(source) > maxExpressionLength {
		return nil, fmt.Errorf("CEL condition exceeds %d characters", maxExpressionLength)
	}
	env, err := cel.NewEnv(
		cel.Variable("request", cel.DynType),
		cel.Variable("steps", cel.DynType),
		cel.ParserExpressionSizeLimit(maxExpressionLength),
		cel.ExpressionNestingDepthLimit(64),
		cel.ExpressionNodeLimit(256),
		cel.CrossTypeNumericComparisons(true),
	)
	if err != nil {
		return nil, fmt.Errorf("create CEL environment: %w", err)
	}
	ast, issues := env.Compile(source)
	if issues != nil && issues.Err() != nil {
		return nil, fmt.Errorf("invalid CEL condition: %w", issues.Err())
	}
	if ast == nil || ast.OutputType() == nil || ast.OutputType().String() != cel.BoolType.String() {
		actual := "unknown"
		if ast != nil && ast.OutputType() != nil {
			actual = ast.OutputType().String()
		}
		return nil, fmt.Errorf("CEL condition must have bool type, got %s", actual)
	}
	program, err := env.Program(ast, cel.CostLimit(maxEvaluationCost))
	if err != nil {
		return nil, fmt.Errorf("build CEL program: %w", err)
	}
	return &compiledExpression{source: source, program: program}, nil
}

func (e *compiledExpression) Evaluate(variables map[string]any) (any, error) {
	out, _, err := e.program.Eval(variables)
	if err != nil {
		return nil, fmt.Errorf("evaluate CEL %q: %w", e.source, err)
	}
	value := out.Value()
	if _, ok := value.(bool); !ok {
		return nil, fmt.Errorf("CEL condition %q returned %T instead of bool", e.source, value)
	}
	return value, nil
}
