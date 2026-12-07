// Package starlarkx embeds a deliberately capability-limited Starlark runtime.
// Programs are compiled once and may be executed concurrently with isolated
// thread/global state for each invocation.
package starlarkx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

const (
	MaxSourceBytes       = 256 << 10
	MaxInputBytes        = 1 << 20
	MaxOutputBytes       = 1 << 20
	MaxDataDepth         = 64
	DefaultExecutionStep = 1_000_000
)

// Program is an immutable, compiled Starlark program.
type Program struct {
	filename string
	program  *starlark.Program
}

// Compile parses and compiles source without executing it. Module loading is
// rejected: scripts are self-contained and cannot import filesystem modules.
func Compile(filename string, source []byte) (*Program, error) {
	if len(source) == 0 {
		return nil, errors.New("script source must not be empty")
	}
	if len(source) > MaxSourceBytes {
		return nil, fmt.Errorf("script source exceeds %d bytes", MaxSourceBytes)
	}
	_, compiled, err := starlark.SourceProgramOptions(&syntax.FileOptions{}, filename, source, starlark.StringDict(nil).Has)
	if err != nil {
		return nil, fmt.Errorf("compile Starlark script: %w", err)
	}
	if compiled.NumLoads() != 0 {
		return nil, errors.New("Starlark load statements are disabled")
	}
	program := &Program{filename: filename, program: compiled}
	thread := &starlark.Thread{Name: "flowruntime-script-validation:" + filename}
	thread.SetMaxExecutionSteps(DefaultExecutionStep)
	thread.Print = func(*starlark.Thread, string) {}
	globals, err := compiled.Init(thread, nil)
	if err != nil {
		return nil, fmt.Errorf("validate Starlark script initialization: %w", err)
	}
	if _, ok := globals["run"].(starlark.Callable); !ok {
		return nil, errors.New("script must define run(input)")
	}
	return program, nil
}

// Run executes the required run(input) function with a fresh Starlark thread.
// The input and output are JSON-shaped values; input is recursively frozen.
func (p *Program) Run(ctx context.Context, input any) (any, error) {
	if p == nil || p.program == nil {
		return nil, errors.New("compiled Starlark program is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	inputBytes, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("encode script input: %w", err)
	}
	if len(inputBytes) > MaxInputBytes {
		return nil, fmt.Errorf("script input exceeds %d bytes", MaxInputBytes)
	}
	starlarkInput, err := toStarlark(input)
	if err != nil {
		return nil, fmt.Errorf("convert script input: %w", err)
	}
	starlarkInput.Freeze()

	thread := &starlark.Thread{Name: "flowruntime-script:" + p.filename}
	thread.SetMaxExecutionSteps(DefaultExecutionStep)
	// Scripts have no observable stdout channel. The default Starlark print
	// implementation writes to stderr, so explicitly suppress it.
	thread.Print = func(*starlark.Thread, string) {}
	// No loader is installed. The compiler also rejects load statements.

	cancelWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			thread.Cancel("execution context cancelled")
		case <-cancelWatch:
		}
	}()
	defer func() {
		close(cancelWatch)
		<-watchDone
	}()

	globals, execErr := p.program.Init(thread, nil)
	if execErr == nil {
		fn, ok := globals["run"].(starlark.Callable)
		if !ok {
			execErr = errors.New("script must define run(input)")
		} else {
			var result starlark.Value
			result, execErr = starlark.Call(thread, fn, starlark.Tuple{starlarkInput}, nil)
			if execErr == nil {
				var output any
				budget := MaxOutputBytes
				output, execErr = fromStarlark(result, &budget)
				if execErr == nil {
					encoded, marshalErr := json.Marshal(output)
					if marshalErr != nil {
						execErr = fmt.Errorf("encode script output: %w", marshalErr)
					} else if len(encoded) > MaxOutputBytes {
						execErr = fmt.Errorf("script output exceeds %d bytes", MaxOutputBytes)
					} else if err := ctx.Err(); err != nil {
						execErr = err
					} else {
						return output, nil
					}
				}
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, fmt.Errorf("execute Starlark script %q: %w", p.filename, execErr)
}

func toStarlark(value any) (starlark.Value, error) {
	return toStarlarkDepth(value, 0)
}

func toStarlarkDepth(value any, depth int) (starlark.Value, error) {
	if depth > MaxDataDepth {
		return nil, fmt.Errorf("script input exceeds maximum data depth of %d", MaxDataDepth)
	}
	switch v := value.(type) {
	case nil:
		return starlark.None, nil
	case bool:
		return starlark.Bool(v), nil
	case string:
		return starlark.String(v), nil
	case int:
		return starlark.MakeInt(v), nil
	case int8:
		return starlark.MakeInt(int(v)), nil
	case int16:
		return starlark.MakeInt(int(v)), nil
	case int32:
		return starlark.MakeInt(int(v)), nil
	case int64:
		return starlark.MakeInt64(v), nil
	case uint:
		return starlark.MakeUint(v), nil
	case uint8:
		return starlark.MakeInt(int(v)), nil
	case uint16:
		return starlark.MakeInt(int(v)), nil
	case uint32:
		return starlark.MakeUint(uint(v)), nil
	case uint64:
		// MakeUint accepts the platform-sized uint type. Reject values that
		// cannot be represented on 32-bit platforms instead of truncating them.
		if v > uint64(^uint(0)) {
			return nil, fmt.Errorf("unsigned integer %d exceeds the platform uint range", v)
		}
		return starlark.MakeUint(uint(v)), nil
	case float32:
		return starlark.Float(v), nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("non-finite numbers are not supported")
		}
		return starlark.Float(v), nil
	case map[string]string:
		out := starlark.NewDict(len(v))
		for key, item := range v {
			if err := out.SetKey(starlark.String(key), starlark.String(item)); err != nil {
				return nil, err
			}
		}
		return out, nil
	case map[string]any:
		out := starlark.NewDict(len(v))
		for key, item := range v {
			converted, err := toStarlarkDepth(item, depth+1)
			if err != nil {
				return nil, fmt.Errorf("field %q: %w", key, err)
			}
			if err := out.SetKey(starlark.String(key), converted); err != nil {
				return nil, err
			}
		}
		return out, nil
	case []string:
		items := make([]starlark.Value, len(v))
		for i, item := range v {
			items[i] = starlark.String(item)
		}
		return starlark.NewList(items), nil
	case []any:
		items := make([]starlark.Value, len(v))
		for i, item := range v {
			converted, err := toStarlarkDepth(item, depth+1)
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			items[i] = converted
		}
		return starlark.NewList(items), nil
	default:
		return nil, fmt.Errorf("unsupported JSON value type %T", value)
	}
}

func fromStarlark(value starlark.Value, budget *int) (any, error) {
	return fromStarlarkDepth(value, budget, 0, make(map[*starlark.List]bool), make(map[*starlark.Dict]bool))
}

func fromStarlarkDepth(value starlark.Value, budget *int, depth int, visitingLists map[*starlark.List]bool, visitingDicts map[*starlark.Dict]bool) (any, error) {
	if depth > MaxDataDepth {
		return nil, fmt.Errorf("script output exceeds maximum data depth of %d", MaxDataDepth)
	}
	if err := consumeOutputBudget(value, budget); err != nil {
		return nil, err
	}
	switch v := value.(type) {
	case starlark.NoneType:
		return nil, nil
	case starlark.Bool:
		return bool(v), nil
	case starlark.String:
		return string(v), nil
	case starlark.Int:
		if n, ok := v.Int64(); ok {
			return n, nil
		}
		return nil, errors.New("Starlark integer is outside the signed 64-bit JSON range")
	case starlark.Float:
		n := float64(v)
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, errors.New("non-finite numbers are not valid JSON")
		}
		return n, nil
	case *starlark.List:
		if visitingLists[v] {
			return nil, errors.New("cyclic Starlark lists are not JSON serializable")
		}
		visitingLists[v] = true
		defer delete(visitingLists, v)
		items := make([]any, v.Len())
		for i := 0; i < v.Len(); i++ {
			item, err := fromStarlarkDepth(v.Index(i), budget, depth+1, visitingLists, visitingDicts)
			if err != nil {
				return nil, fmt.Errorf("list item %d: %w", i, err)
			}
			items[i] = item
		}
		return items, nil
	case starlark.Tuple:
		items := make([]any, len(v))
		for i, value := range v {
			item, err := fromStarlarkDepth(value, budget, depth+1, visitingLists, visitingDicts)
			if err != nil {
				return nil, fmt.Errorf("tuple item %d: %w", i, err)
			}
			items[i] = item
		}
		return items, nil
	case *starlark.Dict:
		if visitingDicts[v] {
			return nil, errors.New("cyclic Starlark dictionaries are not JSON serializable")
		}
		visitingDicts[v] = true
		defer delete(visitingDicts, v)
		out := make(map[string]any, v.Len())
		for _, pair := range v.Items() {
			key, ok := pair[0].(starlark.String)
			if !ok {
				return nil, fmt.Errorf("JSON object keys must be strings, got %s", pair[0].Type())
			}
			item, err := fromStarlarkDepth(pair[1], budget, depth+1, visitingLists, visitingDicts)
			if err != nil {
				return nil, fmt.Errorf("field %q: %w", string(key), err)
			}
			out[string(key)] = item
		}
		return out, nil
	default:
		return nil, fmt.Errorf("Starlark value of type %s is not JSON serializable", value.Type())
	}
}

func consumeOutputBudget(value starlark.Value, budget *int) error {
	switch v := value.(type) {
	case starlark.String:
		*budget -= len(string(v))
	case starlark.Bytes:
		*budget -= len(string(v))
	case *starlark.List:
		*budget -= v.Len() * 2
	case starlark.Tuple:
		*budget -= len(v) * 2
	case *starlark.Dict:
		*budget -= v.Len() * 4
	default:
		*budget -= 16
	}
	if *budget < 0 {
		return fmt.Errorf("script output exceeds %d bytes", MaxOutputBytes)
	}
	return nil
}
