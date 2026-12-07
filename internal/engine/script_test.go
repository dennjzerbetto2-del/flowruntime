package engine

import (
	"context"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/starlarkx"
)

func TestEngineExecutesStarlarkStep(t *testing.T) {
	program, err := starlarkx.Compile("price.star", []byte("def run(input):\n    return {\"total\": input[\"price\"] * input[\"quantity\"]}\n"))
	if err != nil {
		t.Fatal(err)
	}
	eng := New(nil, nil)
	workflow := ir.Workflow{
		Name: "POST /price", Timeout: 2 * time.Second,
		Steps: []ir.Step{{
			ID: "calculated", Kind: ir.StepScript,
			Script: &ir.Script{Program: program, Input: map[string]any{"price": int64(12), "quantity": int64(3)}},
		}},
		Response: ir.Response{Status: 200, Body: "${steps.calculated.body}"},
	}
	response, err := eng.Execute(context.Background(), workflow, expr.Request{}, "req-script")
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	body, ok := response.Body.(map[string]any)
	if !ok || body["total"] != int64(36) {
		t.Fatalf("unexpected response body: %#v", response.Body)
	}
}
