package engine

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
)

type memoryCoordinatedStore struct {
	mu      sync.Mutex
	records map[string]ExecutionRecord
	leases  map[string]ExecutionLease
	tokens  map[string]int64
}

func newMemoryCoordinatedStore() *memoryCoordinatedStore {
	return &memoryCoordinatedStore{records: map[string]ExecutionRecord{}, leases: map[string]ExecutionLease{}, tokens: map[string]int64{}}
}

func (s *memoryCoordinatedStore) Create(ctx context.Context, record ExecutionRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.records[record.ID]; exists {
		return ErrExecutionExists
	}
	s.records[record.ID] = cloneExecutionRecord(record)
	return nil
}

func (s *memoryCoordinatedStore) CreateAndClaim(ctx context.Context, record ExecutionRecord, owner string, ttl time.Duration) (*ExecutionLease, error) {
	if err := s.Create(ctx, record); err != nil {
		return nil, err
	}
	lease, err := s.Claim(ctx, record.ID, owner, ttl)
	if err != nil {
		return nil, err
	}
	return &lease, nil
}

func (s *memoryCoordinatedStore) Get(ctx context.Context, id string) (ExecutionRecord, error) {
	if err := ctx.Err(); err != nil {
		return ExecutionRecord{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[id]
	if !ok {
		return ExecutionRecord{}, ErrExecutionNotFound
	}
	return cloneExecutionRecord(record), nil
}

func (s *memoryCoordinatedStore) Save(ctx context.Context, record ExecutionRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.records[record.ID]; !ok {
		return ErrExecutionNotFound
	}
	s.records[record.ID] = cloneExecutionRecord(record)
	return nil
}

func (s *memoryCoordinatedStore) ListRecoverable(ctx context.Context) ([]ExecutionRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var records []ExecutionRecord
	for _, record := range s.records {
		if record.Status == ExecutionRunning || record.Status == ExecutionInterrupted {
			lease, held := s.leases[record.ID]
			if !held || !lease.ExpiresAt.After(time.Now()) {
				records = append(records, cloneExecutionRecord(record))
			}
		}
	}
	return records, nil
}

func (s *memoryCoordinatedStore) Claim(ctx context.Context, id, owner string, ttl time.Duration) (ExecutionLease, error) {
	if err := ctx.Err(); err != nil {
		return ExecutionLease{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.records[id]
	if !exists {
		return ExecutionLease{}, ErrExecutionNotFound
	}
	if record.Status == ExecutionCompleted {
		return ExecutionLease{}, ErrExecutionAlreadyCompleted
	}
	if current, ok := s.leases[id]; ok && current.ExpiresAt.After(time.Now()) {
		return ExecutionLease{}, ErrExecutionLeaseHeld
	}
	s.tokens[id]++
	lease := ExecutionLease{ExecutionID: id, Owner: owner, Token: s.tokens[id], ExpiresAt: time.Now().Add(ttl)}
	s.leases[id] = lease
	return lease, nil
}

func (s *memoryCoordinatedStore) Renew(ctx context.Context, lease ExecutionLease, ttl time.Duration) (ExecutionLease, error) {
	if err := ctx.Err(); err != nil {
		return ExecutionLease{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.leases[lease.ExecutionID]
	if !ok || current.Owner != lease.Owner || current.Token != lease.Token || !current.ExpiresAt.After(time.Now()) {
		return ExecutionLease{}, ErrExecutionLeaseLost
	}
	current.ExpiresAt = time.Now().Add(ttl)
	s.leases[lease.ExecutionID] = current
	return current, nil
}

func (s *memoryCoordinatedStore) Release(ctx context.Context, lease ExecutionLease) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.leases[lease.ExecutionID]
	if !ok || current.Owner != lease.Owner || current.Token != lease.Token {
		return ErrExecutionLeaseLost
	}
	delete(s.leases, lease.ExecutionID)
	return nil
}

func (s *memoryCoordinatedStore) SaveWithLease(ctx context.Context, record ExecutionRecord, lease ExecutionLease) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.leases[lease.ExecutionID]
	if !ok || current.Owner != lease.Owner || current.Token != lease.Token || !current.ExpiresAt.After(time.Now()) {
		return ErrExecutionLeaseLost
	}
	s.records[record.ID] = cloneExecutionRecord(record)
	return nil
}

func TestCoordinatedStoreFencesStaleWorkers(t *testing.T) {
	store := newMemoryCoordinatedStore()
	now := time.Now().UTC()
	record := ExecutionRecord{ID: "lease-1", WorkflowName: "lease-test", Status: ExecutionRunning, CreatedAt: now, UpdatedAt: now}
	first, err := store.CreateAndClaim(context.Background(), record, "worker-a", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(context.Background(), record.ID, "worker-b", time.Second); !errors.Is(err, ErrExecutionLeaseHeld) {
		t.Fatalf("second worker claim error=%v, want lease held", err)
	}
	store.mu.Lock()
	stale := store.leases[record.ID]
	stale.ExpiresAt = time.Now().Add(-time.Second)
	store.leases[record.ID] = stale
	store.mu.Unlock()
	second, err := store.Claim(context.Background(), record.ID, "worker-b", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if second.Token <= first.Token {
		t.Fatalf("fencing token did not increase: first=%d second=%d", first.Token, second.Token)
	}
	if err := store.SaveWithLease(context.Background(), record, *first); !errors.Is(err, ErrExecutionLeaseLost) {
		t.Fatalf("stale worker save error=%v, want lease lost", err)
	}
	if err := store.SaveWithLease(context.Background(), record, second); err != nil {
		t.Fatalf("current worker save: %v", err)
	}
}

type blockingLeaseExecutor struct {
	entered chan struct{}
	release chan struct{}
}

func (e blockingLeaseExecutor) Kind() ir.StepKind { return "blocking-lease-test" }
func (e blockingLeaseExecutor) Execute(ctx context.Context, _ *ExecutionContext, _ ir.Step) (expr.StepResult, error) {
	select {
	case e.entered <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return expr.StepResult{}, ctx.Err()
	case <-e.release:
		return expr.StepResult{Status: 200, Body: map[string]any{"done": true}}, nil
	}
}

func TestEnginePreventsConcurrentResumeAcrossWorkers(t *testing.T) {
	store := newMemoryCoordinatedStore()
	workflow := ir.Workflow{Name: "distributed-claim", Timeout: 5 * time.Second, Steps: []ir.Step{{ID: "wait", Kind: "blocking-lease-test"}}, Response: ir.Response{Status: 200, Body: "${steps.wait.body}"}}
	first, err := NewWithOptions(nil, nil, Options{Store: store, WorkerID: "worker-a", LeaseDuration: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewWithOptions(nil, nil, Options{Store: store, WorkerID: "worker-b", LeaseDuration: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	blocker := blockingLeaseExecutor{entered: make(chan struct{}, 1), release: make(chan struct{})}
	if err := first.Register(blocker); err != nil {
		t.Fatal(err)
	}
	if err := second.Register(blockingLeaseExecutor{entered: make(chan struct{}, 1), release: make(chan struct{})}); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, execErr := first.Execute(context.Background(), workflow, expr.Request{}, "shared-execution")
		result <- execErr
	}()
	select {
	case <-blocker.entered:
	case <-time.After(time.Second):
		t.Fatal("first worker did not enter step")
	}
	_, resumeErr := second.Resume(context.Background(), workflow, "shared-execution")
	if !errors.Is(resumeErr, ErrExecutionLeaseHeld) {
		t.Fatalf("second worker resume error=%v, want lease held", resumeErr)
	}
	close(blocker.release)
	select {
	case execErr := <-result:
		if execErr != nil {
			t.Fatalf("first worker execution failed: %v", execErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first worker did not finish")
	}
}
