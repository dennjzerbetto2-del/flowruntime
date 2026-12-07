// Package expr resolves FlowRuntime v0.1 variable references. It is deliberately
// not a CEL evaluator: only documented request/steps references are supported.
package expr

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
)

type Request struct {
	Path    map[string]any
	Query   map[string]any
	Headers map[string]string
	Body    any
}
type StepResult struct {
	Status  int
	Headers map[string]string
	Body    any
	Skipped bool
}
type Context struct {
	Request Request
	Steps   map[string]StepResult
}

var placeholderRE = regexp.MustCompile(`\$\{([^}]+)\}`)

func Resolve(value any, ctx Context) (any, error) {
	switch v := value.(type) {
	case string:
		return resolveString(v, ctx)
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			y, err := Resolve(x, ctx)
			if err != nil {
				return nil, fmt.Errorf("field %s: %w", k, err)
			}
			out[k] = y
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			y, err := Resolve(x, ctx)
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			out[i] = y
		}
		return out, nil
	default:
		return value, nil
	}
}

func resolveString(s string, ctx Context) (any, error) {
	matches := placeholderRE.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s, nil
	}
	if len(matches) == 1 && matches[0][0] == 0 && matches[0][1] == len(s) {
		return lookup(s[matches[0][2]:matches[0][3]], ctx)
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(s[last:m[0]])
		v, err := lookup(s[m[2]:m[3]], ctx)
		if err != nil {
			return nil, err
		}
		b.WriteString(fmt.Sprint(v))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String(), nil
}

func lookup(ref string, ctx Context) (any, error) {
	parts := strings.Split(ref, ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("invalid reference ${%s}", ref)
	}
	var root any
	switch parts[0] {
	case "request":
		switch parts[1] {
		case "path":
			root = ctx.Request.Path
		case "query":
			root = ctx.Request.Query
		case "header":
			if len(parts) < 3 {
				return nil, fmt.Errorf("header reference requires a name: ${%s}", ref)
			}
			for k, v := range ctx.Request.Headers {
				if strings.EqualFold(k, parts[2]) {
					if len(parts) == 3 {
						return v, nil
					}
					return descend(v, parts[3:], ref)
				}
			}
			return nil, fmt.Errorf("unknown request header in ${%s}", ref)
		case "body":
			root = ctx.Request.Body
		default:
			return nil, fmt.Errorf("unknown request namespace in ${%s}", ref)
		}
		return descend(root, parts[2:], ref)
	case "steps":
		if len(parts) < 3 {
			return nil, fmt.Errorf("step reference requires an id and property: ${%s}", ref)
		}
		step, ok := ctx.Steps[parts[1]]
		if !ok {
			return nil, fmt.Errorf("step %q has not produced a value", parts[1])
		}
		switch parts[2] {
		case "body":
			root = step.Body
		case "status":
			root = step.Status
		case "headers":
			root = step.Headers
		case "skipped":
			root = step.Skipped
		default:
			return nil, fmt.Errorf("unknown step property %q in ${%s}", parts[2], ref)
		}
		return descend(root, parts[3:], ref)
	default:
		return nil, fmt.Errorf("unknown reference root in ${%s}", ref)
	}
}

func descend(v any, parts []string, ref string) (any, error) {
	for _, p := range parts {
		if p == "" {
			continue
		}
		switch x := v.(type) {
		case map[string]any:
			var ok bool
			v, ok = x[p]
			if !ok {
				return nil, fmt.Errorf("unknown field %q in ${%s}", p, ref)
			}
		case map[string]string:
			var ok bool
			v, ok = x[p]
			if !ok {
				return nil, fmt.Errorf("unknown field %q in ${%s}", p, ref)
			}
		case []any:
			var i int
			if _, err := fmt.Sscanf(p, "%d", &i); err != nil || i < 0 || i >= len(x) {
				return nil, fmt.Errorf("invalid array index %q in ${%s}", p, ref)
			}
			v = x[i]
		default:
			rv := reflect.ValueOf(v)
			if rv.IsValid() && rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String {
				key := reflect.ValueOf(p)
				item := rv.MapIndex(key)
				if !item.IsValid() {
					return nil, fmt.Errorf("unknown field %q in ${%s}", p, ref)
				}
				v = item.Interface()
			} else {
				return nil, fmt.Errorf("cannot access %q in ${%s}", p, ref)
			}
		}
	}
	return v, nil
}
