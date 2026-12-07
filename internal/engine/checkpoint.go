package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
)

type checkpointSession struct {
	mu     sync.Mutex
	store  ExecutionStore
	lease  *ExecutionLease
	record ExecutionRecord
}

func newCheckpointSession(store ExecutionStore, record ExecutionRecord, lease ...*ExecutionLease) *checkpointSession {
	session := &checkpointSession{store: store, record: record}
	if len(lease) > 0 {
		session.lease = lease[0]
	}
	return session
}

func (s *checkpointSession) snapshot() ExecutionRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneExecutionRecord(s.record)
}

func (s *checkpointSession) startStep(stepID string) error {
	return s.update(func(record *ExecutionRecord) {
		record.CurrentStep = stepID
		record.Error = ""
	})
}

func (s *checkpointSession) completeStep(step ir.Step, result expr.StepResult) error {
	return s.update(func(record *ExecutionRecord) {
		if record.Steps == nil {
			record.Steps = make(map[string]expr.StepResult)
		}
		record.Steps[step.ID] = result
		if !containsString(record.CompletedSteps, step.ID) {
			record.CompletedSteps = append(record.CompletedSteps, step.ID)
		}
		record.CurrentStep = ""
		for _, id := range nestedStepIDs(step) {
			delete(record.Attempts, id)
			delete(record.RetryAt, id)
		}
	})
}

func (s *checkpointSession) recordAttempt(stepID string, attempt int) error {
	return s.update(func(record *ExecutionRecord) {
		if record.Attempts == nil {
			record.Attempts = make(map[string]int)
		}
		record.Attempts[stepID] = attempt
		delete(record.RetryAt, stepID)
		record.CurrentStep = stepID
	})
}

func (s *checkpointSession) recordRetry(stepID string, nextAttempt int, retryAt time.Time) error {
	return s.update(func(record *ExecutionRecord) {
		if record.Attempts == nil {
			record.Attempts = make(map[string]int)
		}
		if record.RetryAt == nil {
			record.RetryAt = make(map[string]time.Time)
		}
		record.Attempts[stepID] = nextAttempt
		record.RetryAt[stepID] = retryAt
		record.CurrentStep = stepID
	})
}

func (s *checkpointSession) complete(result Response) error {
	return s.update(func(record *ExecutionRecord) {
		record.Status = ExecutionCompleted
		record.CurrentStep = ""
		record.Error = ""
		record.Result = &Response{Status: result.Status, Body: cloneJSONValue(result.Body)}
	})
}

func (s *checkpointSession) finish(status ExecutionStatus, err error) error {
	return s.update(func(record *ExecutionRecord) {
		record.Status = status
		record.CurrentStep = ""
		if err != nil {
			// Persist only a stable code; raw error strings may contain URLs,
			// upstream response fragments or credentials.
			record.Error = safeExecutionErrorCode(err)
		} else {
			record.Error = ""
		}
	})
}

func (s *checkpointSession) update(change func(*ExecutionRecord)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.record)
	s.record.UpdatedAt = time.Now().UTC()
	storeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	record := cloneExecutionRecord(s.record)
	if s.lease != nil {
		coordinated, ok := s.store.(CoordinatedExecutionStore)
		if !ok {
			return fmt.Errorf("execution store lost lease capability")
		}
		return coordinated.SaveWithLease(storeCtx, record, *s.lease)
	}
	return s.store.Save(storeCtx, record)
}

func safeExecutionErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) && coded.ErrorCode() != "" {
		return coded.ErrorCode()
	}
	return "FLOW_INTERNAL_ERROR"
}

func cloneExecutionRecord(in ExecutionRecord) ExecutionRecord {
	out := in
	out.Request = expr.Request{
		Path: cloneAnyMap(in.Request.Path), Query: cloneAnyMap(in.Request.Query),
		Headers: cloneStringMap(in.Request.Headers), Body: cloneJSONValue(in.Request.Body),
	}
	out.Steps = cloneStepResults(in.Steps)
	if in.Result != nil {
		out.Result = &Response{Status: in.Result.Status, Body: cloneJSONValue(in.Result.Body)}
	}
	out.CompletedSteps = append([]string(nil), in.CompletedSteps...)
	out.Attempts = make(map[string]int, len(in.Attempts))
	for key, value := range in.Attempts {
		out.Attempts[key] = value
	}
	out.RetryAt = make(map[string]time.Time, len(in.RetryAt))
	for key, value := range in.RetryAt {
		out.RetryAt[key] = value
	}
	return out
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func nestedStepIDs(step ir.Step) []string {
	ids := []string{step.ID}
	if step.Parallel != nil {
		for _, child := range step.Parallel.Steps {
			ids = append(ids, nestedStepIDs(child)...)
		}
	}
	return ids
}

type workflowFingerprint struct {
	Name           string            `json:"name"`
	DependencyHash string            `json:"dependencyHash"`
	Timeout        int64             `json:"timeout"`
	Steps          []stepFingerprint `json:"steps"`
	Response       ir.Response       `json:"response"`
}

type stepFingerprint struct {
	ID        string               `json:"id"`
	Kind      ir.StepKind          `json:"kind"`
	When      string               `json:"when,omitempty"`
	Call      *ir.Call             `json:"call,omitempty"`
	Transform *ir.Transform        `json:"transform,omitempty"`
	Parallel  *parallelFingerprint `json:"parallel,omitempty"`
	Script    *scriptFingerprint   `json:"script,omitempty"`
	Payload   json.RawMessage      `json:"payload,omitempty"`
}

type parallelFingerprint struct {
	Timeout        int64             `json:"timeout"`
	MaxConcurrency int               `json:"maxConcurrency"`
	ErrorPolicy    string            `json:"errorPolicy"`
	Steps          []stepFingerprint `json:"steps"`
}

type scriptFingerprint struct {
	File       string `json:"file"`
	SourceHash string `json:"sourceHash"`
	Input      any    `json:"input,omitempty"`
}

func fingerprintDependencies(dependencies map[string]ir.Dependency) (string, error) {
	data, err := json.Marshal(dependencies)
	if err != nil {
		return "", fmt.Errorf("serialize dependency fingerprint: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func fingerprintWorkflow(workflow ir.Workflow, dependencyHash string) (string, error) {
	fingerprint := workflowFingerprint{
		Name: workflow.Name, DependencyHash: dependencyHash, Timeout: int64(workflow.Timeout),
		Response: workflow.Response, Steps: make([]stepFingerprint, 0, len(workflow.Steps)),
	}
	for _, step := range workflow.Steps {
		item, err := fingerprintStep(step)
		if err != nil {
			return "", err
		}
		fingerprint.Steps = append(fingerprint.Steps, item)
	}
	data, err := json.Marshal(fingerprint)
	if err != nil {
		return "", fmt.Errorf("serialize workflow fingerprint: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func fingerprintStep(step ir.Step) (stepFingerprint, error) {
	item := stepFingerprint{ID: step.ID, Kind: step.Kind, Payload: nil}
	if step.When != nil {
		item.When = step.When.Source
	}
	item.Call = step.Call
	item.Transform = step.Transform
	if step.Payload != nil {
		payload, err := json.Marshal(step.Payload)
		if err != nil {
			return stepFingerprint{}, fmt.Errorf("step %q payload is not JSON-serializable: %w", step.ID, err)
		}
		item.Payload = payload
	}
	if step.Script != nil {
		item.Script = &scriptFingerprint{File: step.Script.File, SourceHash: step.Script.SourceHash, Input: step.Script.Input}
	}
	if step.Parallel != nil {
		parallel := &parallelFingerprint{
			Timeout: int64(step.Parallel.Timeout), MaxConcurrency: step.Parallel.MaxConcurrency,
			ErrorPolicy: step.Parallel.ErrorPolicy, Steps: make([]stepFingerprint, 0, len(step.Parallel.Steps)),
		}
		for _, child := range step.Parallel.Steps {
			childFingerprint, err := fingerprintStep(child)
			if err != nil {
				return stepFingerprint{}, err
			}
			parallel.Steps = append(parallel.Steps, childFingerprint)
		}
		item.Parallel = parallel
	}
	return item, nil
}
