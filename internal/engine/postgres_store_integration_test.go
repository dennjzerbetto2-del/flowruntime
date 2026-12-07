package engine

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresStoreLeaseProtocolIntegration(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_POSTGRES_DSN is not configured")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	workerID, err := newWorkerID()
	if err != nil {
		t.Fatal(err)
	}
	executionID := "integration-" + workerID
	now := time.Now().UTC()
	record := ExecutionRecord{ID: executionID, WorkflowName: "postgres-lease-test", Status: ExecutionRunning, CreatedAt: now, UpdatedAt: now, Steps: map[string]expr.StepResult{}}
	first, err := store.CreateAndClaim(ctx, record, "worker-a", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(context.Background(), `DELETE FROM flowruntime_executions WHERE execution_id = $1`, executionID)
	if _, err := store.Claim(ctx, executionID, "worker-b", 5*time.Second); !errors.Is(err, ErrExecutionLeaseHeld) {
		t.Fatalf("second claim error=%v, want lease held", err)
	}
	listed, err := store.List(ctx, ExecutionListOptions{Workflow: "postgres-lease-test", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != executionID {
		t.Fatalf("execution inspector query returned unexpected records: %+v", listed)
	}
	if err := store.Release(ctx, *first); err != nil {
		t.Fatal(err)
	}
	second, err := store.Claim(ctx, executionID, "worker-b", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if second.Token <= first.Token {
		t.Fatalf("fencing token did not increase: first=%d second=%d", first.Token, second.Token)
	}
	if err := store.SaveWithLease(ctx, record, *first); !errors.Is(err, ErrExecutionLeaseLost) {
		t.Fatalf("stale checkpoint error=%v, want lease lost", err)
	}
	record.Status = ExecutionCompleted
	record.UpdatedAt = time.Now().UTC()
	if err := store.SaveWithLease(ctx, record, second); err != nil {
		t.Fatalf("current worker checkpoint: %v", err)
	}
}
