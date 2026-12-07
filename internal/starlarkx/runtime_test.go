package starlarkx

import (
	"context"
	"strings"
	"testing"
)

func TestCompileAndRunJSONTransform(t *testing.T) {
	program, err := Compile("normalize.star", []byte(`def run(input):
    total = input["unitPrice"] * input["quantity"]
    return {
        "orderId": input["orderId"],
        "total": total,
        "eligible": total >= 100,
    }
`))
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}

	got, err := program.Run(context.Background(), map[string]any{
		"orderId": "ord-42", "unitPrice": int64(25), "quantity": int64(4),
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	result, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("Run() type = %T, want map[string]any", got)
	}
	if result["orderId"] != "ord-42" || result["total"] != int64(100) || result["eligible"] != true {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestCompileRejectsLoadStatements(t *testing.T) {
	_, err := Compile("unsafe.star", []byte("load(\"other.star\", \"value\")\ndef run(input):\n    return value\n"))
	if err == nil || !strings.Contains(err.Error(), "load statements are disabled") {
		t.Fatalf("Compile() error = %v, want load disabled", err)
	}
}

func TestCompileRequiresRunFunction(t *testing.T) {
	_, err := Compile("missing.star", []byte("answer = 42\n"))
	if err == nil || !strings.Contains(err.Error(), "must define run(input)") {
		t.Fatalf("Compile() error = %v, want missing run function", err)
	}
}

func TestRunEnforcesInstructionBudget(t *testing.T) {
	program, err := Compile("loop.star", []byte("def run(input):\n    for i in range(100000000):\n        pass\n"))
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	_, err = program.Run(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "too many steps") {
		t.Fatalf("Run() error = %v, want instruction budget error", err)
	}
}

func TestRunFreezesInput(t *testing.T) {
	program, err := Compile("mutate.star", []byte("def run(input):\n    input[\"value\"] = 2\n    return input\n"))
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	_, err = program.Run(context.Background(), map[string]any{"value": int64(1)})
	if err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("Run() error = %v, want immutable input error", err)
	}
}

func TestRunRejectsNonJSONOutput(t *testing.T) {
	program, err := Compile("bytes.star", []byte(`def run(input):
    return b"not-json"
`))
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	_, err = program.Run(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "not JSON serializable") {
		t.Fatalf("Run() error = %v, want JSON serialization error", err)
	}
}

func TestRunRejectsCyclicOutput(t *testing.T) {
	program, err := Compile("cycle.star", []byte(`def run(input):
    value = []
    value.append(value)
    return value
`))
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	_, err = program.Run(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "cyclic Starlark lists") {
		t.Fatalf("Run() error = %v, want cyclic output error", err)
	}
}

func TestProgramRunsConcurrentlyWithIsolatedGlobals(t *testing.T) {
	program, err := Compile("concurrent.star", []byte(`counter = []

def run(input):
    counter.append(input["request"])
    return len(counter)
`))
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	const workers = 16
	results := make(chan any, workers)
	errors := make(chan error, workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			result, runErr := program.Run(context.Background(), map[string]any{"request": i})
			if runErr != nil {
				errors <- runErr
				return
			}
			results <- result
		}()
	}
	for i := 0; i < workers; i++ {
		select {
		case err := <-errors:
			t.Fatalf("concurrent Run() error = %v", err)
		case result := <-results:
			if result != int64(1) {
				t.Fatalf("concurrent invocation shared module globals: result=%#v", result)
			}
		}
	}
}

func TestRunConvertsUnsignedIntegerInputs(t *testing.T) {
	program, err := Compile("unsigned.star", []byte(`def run(input):
    return input["value"]
`))
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}

	tests := []struct {
		name  string
		value any
	}{
		{name: "uint", value: uint(42)},
		{name: "uint32", value: uint32(42)},
		{name: "uint64", value: uint64(42)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, runErr := program.Run(context.Background(), map[string]any{"value": tt.value})
			if runErr != nil {
				t.Fatalf("Run() error = %v", runErr)
			}
			if got != int64(42) {
				t.Fatalf("Run() = %#v, want int64(42)", got)
			}
		})
	}
}
