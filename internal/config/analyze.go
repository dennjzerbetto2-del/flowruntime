package config

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var placeholderReferenceRE = regexp.MustCompile(`\$\{([^}]+)\}`)

type stepDescriptor struct {
	id         string
	index      int
	parallelAt int // -1 for top-level steps; otherwise the parent parallel step index
	produces   bool
	isParallel bool
}

type referenceSite struct {
	index      int
	parallelAt int // -1 outside a parallel branch
	stepID     string
}

type stepReference struct {
	parts            []string
	propertyRequired bool
}

// analyzeStepReferences performs conservative, order-aware validation of step
// references. It mirrors the runtime visibility rules: sequential steps can
// read earlier results; parallel branches share only the snapshot from before
// the group and cannot read sibling results.
func analyzeStepReferences(cfg *Config) []Diagnostic {
	var diagnostics []Diagnostic
	for endpointIndex, endpoint := range cfg.Endpoints {
		endpointPath := fmt.Sprintf("endpoints[%d]", endpointIndex)
		descriptors := make(map[string]stepDescriptor)
		stepByID := make(map[string]Step)
		for stepIndex, step := range endpoint.Steps {
			if step.ID != "" {
				if _, exists := descriptors[step.ID]; !exists {
					descriptors[step.ID] = stepDescriptor{id: step.ID, index: stepIndex, parallelAt: -1, produces: step.Return == nil, isParallel: step.Parallel != nil}
					stepByID[step.ID] = step
				}
			}
			if step.Parallel != nil {
				for _, child := range step.Parallel.Steps {
					if child.ID == "" {
						continue
					}
					if _, exists := descriptors[child.ID]; !exists {
						descriptors[child.ID] = stepDescriptor{id: child.ID, index: stepIndex, parallelAt: stepIndex, produces: child.Return == nil, isParallel: child.Parallel != nil}
						stepByID[child.ID] = child
					}
				}
			}
		}

		addReference := func(path string, ref stepReference, site referenceSite) {
			if len(ref.parts) == 0 || ref.parts[0] != "steps" {
				return
			}
			if len(ref.parts) < 2 || ref.parts[1] == "" {
				diagnostics = append(diagnostics, diagnosticAt(cfg, "FLOW-REF-004", path, "step reference must include a step id and result property"))
				return
			}
			targetID := ref.parts[1]
			target, exists := descriptors[targetID]
			if !exists {
				diagnostics = append(diagnostics, diagnosticAt(cfg, "FLOW-REF-001", path, fmt.Sprintf("unknown step reference %q", targetID)))
				return
			}
			if !target.produces {
				diagnostics = append(diagnostics, diagnosticAt(cfg, "FLOW-REF-003", path, fmt.Sprintf("step %q does not produce a result", targetID)))
				return
			}
			if !stepVisibleAt(target, site) {
				if site.parallelAt >= 0 && target.parallelAt == site.parallelAt {
					if target.id == site.stepID {
						diagnostics = append(diagnostics, diagnosticAt(cfg, "FLOW-REF-002", path, fmt.Sprintf("step %q cannot reference itself before producing a result", targetID)))
					} else {
						diagnostics = append(diagnostics, diagnosticAt(cfg, "FLOW-REF-002", path, fmt.Sprintf("parallel branch cannot read sibling step %q; branches share only the snapshot from before the parallel group", targetID)))
					}
				} else {
					diagnostics = append(diagnostics, diagnosticAt(cfg, "FLOW-REF-002", path, fmt.Sprintf("step %q is not available yet; references may target only completed earlier steps", targetID)))
				}
				return
			}
			if len(ref.parts) < 3 {
				if !ref.propertyRequired {
					return
				}
				diagnostics = append(diagnostics, diagnosticAt(cfg, "FLOW-REF-004", path, "step reference must select body, status, headers or skipped"))
				return
			}
			if target.isParallel && ref.parts[2] == "body" && len(ref.parts) > 3 {
				group, ok := stepByID[targetID]
				if !ok {
					return
				}
				validateParallelBranchPath(cfg, path, group, ref.parts, 2, &diagnostics)
				return
			}
			validateStepResultProperty(cfg, path, ref.parts, 2, &diagnostics)
		}

		var scanValue func(any, string, referenceSite)
		scanValue = func(value any, path string, site referenceSite) {
			switch typed := value.(type) {
			case string:
				for _, match := range placeholderReferenceRE.FindAllStringSubmatch(typed, -1) {
					parts := strings.Split(strings.TrimSpace(match[1]), ".")
					if len(parts) > 0 && parts[0] == "steps" {
						addReference(path, stepReference{parts: parts, propertyRequired: true}, site)
					}
				}
			case map[string]any:
				keys := make([]string, 0, len(typed))
				for key := range typed {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				for _, key := range keys {
					scanValue(typed[key], path+"."+key, site)
				}
			case map[string]string:
				keys := make([]string, 0, len(typed))
				for key := range typed {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				for _, key := range keys {
					scanValue(typed[key], path+"."+key, site)
				}
			case []any:
				for index, item := range typed {
					scanValue(item, fmt.Sprintf("%s[%d]", path, index), site)
				}
			case []string:
				for index, item := range typed {
					scanValue(item, fmt.Sprintf("%s[%d]", path, index), site)
				}
			}
		}

		var scanStep func(Step, string, referenceSite)
		scanStep = func(step Step, stepPath string, site referenceSite) {
			if strings.TrimSpace(step.When) != "" {
				for _, ref := range extractCELStepReferences(step.When) {
					addReference(stepPath+".when", ref, site)
				}
			}
			if step.Call != nil {
				callPath := stepPath + ".call"
				scanValue(step.Call.Path, callPath+".path", site)
				scanValue(step.Call.IdempotencyKey, callPath+".idempotencyKey", site)
				scanValue(step.Call.Query, callPath+".query", site)
				scanValue(step.Call.Headers, callPath+".headers", site)
				scanValue(step.Call.Body, callPath+".body", site)
			}
			if step.Transform != nil {
				scanValue(step.Transform.Value, stepPath+".transform.value", site)
			}
			if step.Script != nil {
				scanValue(step.Script.Input, stepPath+".script.input", site)
			}
			if step.Return != nil {
				scanValue(step.Return.Body, stepPath+".return.body", site)
			}
			if step.Parallel != nil {
				for childIndex, child := range step.Parallel.Steps {
					childPath := fmt.Sprintf("%s.parallel.steps[%d]", stepPath, childIndex)
					childSite := referenceSite{index: site.index, parallelAt: site.index, stepID: child.ID}
					scanStep(child, childPath, childSite)
				}
			}
		}

		for stepIndex, step := range endpoint.Steps {
			stepPath := fmt.Sprintf("%s.steps[%d]", endpointPath, stepIndex)
			site := referenceSite{index: stepIndex, parallelAt: -1, stepID: step.ID}
			scanStep(step, stepPath, site)
		}
		if endpoint.Response != nil {
			scanValue(endpoint.Response.Body, endpointPath+".response.body", referenceSite{index: len(endpoint.Steps), parallelAt: -1})
		}
	}
	return diagnostics
}

// validateParallelBranchPath validates a static path through nested parallel
// result maps. The payload beneath a leaf branch's body remains dynamic JSON.
func validateParallelBranchPath(cfg *Config, path string, group Step, parts []string, index int, diagnostics *[]Diagnostic) {
	if group.Parallel == nil || index >= len(parts) || parts[index] != "body" {
		*diagnostics = append(*diagnostics, diagnosticAt(cfg, "FLOW-REF-004", path, "parallel reference must select body and a branch id"))
		return
	}
	index++
	if index >= len(parts) {
		return
	}
	branchID := parts[index]
	var branch *Step
	for i := range group.Parallel.Steps {
		if group.Parallel.Steps[i].ID == branchID {
			branch = &group.Parallel.Steps[i]
			break
		}
	}
	if branch == nil {
		*diagnostics = append(*diagnostics, diagnosticAt(cfg, "FLOW-REF-001", path, fmt.Sprintf("parallel group %q has no branch step %q", group.ID, branchID)))
		return
	}
	index++
	if index == len(parts) {
		return
	} // The complete branch result is a valid dynamic value.
	if parts[index] != "body" {
		validateStepResultProperty(cfg, path, parts, index, diagnostics)
		return
	}
	index++
	if index == len(parts) {
		return
	} // The complete branch body is dynamic JSON.
	if branch.Parallel != nil {
		validateParallelBranchPath(cfg, path, *branch, parts, index-1, diagnostics)
	}
}

func validateStepResultProperty(cfg *Config, path string, parts []string, propertyIndex int, diagnostics *[]Diagnostic) {
	if propertyIndex >= len(parts) {
		*diagnostics = append(*diagnostics, diagnosticAt(cfg, "FLOW-REF-004", path, "step reference must select body, status, headers or skipped"))
		return
	}
	property := parts[propertyIndex]
	switch property {
	case "body", "headers":
		// The shape of upstream JSON and headers is dynamic.
	case "status", "skipped":
		if len(parts) > propertyIndex+1 {
			*diagnostics = append(*diagnostics, diagnosticAt(cfg, "FLOW-REF-005", path, fmt.Sprintf("step property %q is scalar and cannot be dereferenced", property)))
		}
	default:
		*diagnostics = append(*diagnostics, diagnosticAt(cfg, "FLOW-REF-004", path, fmt.Sprintf("unknown result property %q; expected body, status, headers or skipped", property)))
	}
}

func diagnosticAt(cfg *Config, code, path, message string) Diagnostic {
	position := cfg.SourcePosition(path)
	return Diagnostic{Code: code, Path: path, Message: message, File: cfg.SourceFile(path), Line: position.Line, Column: position.Column}
}

func stepVisibleAt(target stepDescriptor, site referenceSite) bool {
	if site.parallelAt >= 0 {
		if target.parallelAt >= 0 {
			return target.parallelAt < site.parallelAt
		}
		return target.index < site.parallelAt
	}
	if target.parallelAt >= 0 {
		return target.parallelAt < site.index
	}
	return target.index < site.index
}

// extractCELStepReferences scans CEL source while ignoring quoted strings and
// comments. It recognizes both steps.name and steps["name"] selectors. Dynamic
// index expressions are intentionally left to runtime because their key cannot
// be established statically.
func extractCELStepReferences(source string) []stepReference {
	var references []stepReference
	for i := 0; i < len(source); {
		if source[i] == '"' || source[i] == '\'' {
			i = skipCELQuoted(source, i)
			continue
		}
		if i+1 < len(source) && source[i:i+2] == "//" {
			for i < len(source) && source[i] != '\n' {
				i++
			}
			continue
		}
		if !isCELIdentifierStart(source[i]) || (i > 0 && isCELIdentifierPart(source[i-1])) {
			i++
			continue
		}
		start := i
		for i < len(source) && isCELIdentifierPart(source[i]) {
			i++
		}
		if source[start:i] != "steps" {
			continue
		}
		selector, next, ok := readCELSelector(source, skipCELSpace(source, i))
		if !ok {
			continue
		}
		parts := []string{"steps", selector}
		j := next
		for {
			j = skipCELSpace(source, j)
			if j >= len(source) {
				break
			}
			if source[j] == '.' {
				field, after, valid := readCELIdentifier(source, skipCELSpace(source, j+1))
				if !valid {
					break
				}
				parts = append(parts, field)
				j = after
				continue
			}
			if source[j] == '[' {
				field, after, valid := readCELStringSelector(source, skipCELSpace(source, j+1))
				if !valid {
					break
				}
				parts = append(parts, field)
				j = after
				continue
			}
			break
		}
		references = append(references, stepReference{parts: parts})
		i = next
	}
	return references
}

func skipCELQuoted(source string, start int) int {
	quote := source[start]
	for i := start + 1; i < len(source); i++ {
		if source[i] == '\\' {
			i++
			continue
		}
		if source[i] == quote {
			return i + 1
		}
	}
	return len(source)
}

func skipCELSpace(source string, index int) int {
	for index < len(source) && (source[index] == ' ' || source[index] == '\t' || source[index] == '\r' || source[index] == '\n') {
		index++
	}
	return index
}

func readCELSelector(source string, index int) (string, int, bool) {
	if index >= len(source) {
		return "", index, false
	}
	if source[index] == '.' {
		return readCELIdentifier(source, skipCELSpace(source, index+1))
	}
	if source[index] == '[' {
		return readCELStringSelector(source, skipCELSpace(source, index+1))
	}
	return "", index, false
}

func readCELStringSelector(source string, index int) (string, int, bool) {
	if index >= len(source) || (source[index] != '"' && source[index] != '\'') {
		return "", index, false
	}
	quote := source[index]
	start := index + 1
	for i := start; i < len(source); i++ {
		if source[i] == '\\' {
			i++
			continue
		}
		if source[i] == quote {
			value := source[start:i]
			close := skipCELSpace(source, i+1)
			if close >= len(source) || source[close] != ']' {
				return "", close, false
			}
			return value, close + 1, true
		}
	}
	return "", len(source), false
}

func readCELIdentifier(source string, index int) (string, int, bool) {
	if index >= len(source) || !isCELIdentifierStart(source[index]) {
		return "", index, false
	}
	start := index
	for index < len(source) && isCELIdentifierPart(source[index]) {
		index++
	}
	return source[start:index], index, true
}

func isCELIdentifierStart(char byte) bool {
	return char == '_' || (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
}

func isCELIdentifierPart(char byte) bool {
	return isCELIdentifierStart(char) || (char >= '0' && char <= '9')
}
