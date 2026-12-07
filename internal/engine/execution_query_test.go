package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
)

func TestFileStoreListFiltersOrdersAndPaginates(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "executions"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	records := []ExecutionRecord{
		{ID: "older", WorkflowName: "orders", Status: ExecutionCompleted, CreatedAt: base, UpdatedAt: base, Steps: map[string]expr.StepResult{}},
		{ID: "newer", WorkflowName: "orders", Status: ExecutionFailed, CreatedAt: base.Add(time.Minute), UpdatedAt: base.Add(time.Minute), Steps: map[string]expr.StepResult{}},
		{ID: "other", WorkflowName: "payments", Status: ExecutionFailed, CreatedAt: base.Add(2 * time.Minute), UpdatedAt: base.Add(2 * time.Minute), Steps: map[string]expr.StepResult{}},
	}
	for _, record := range records {
		if err := store.Create(context.Background(), record); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.List(context.Background(), ExecutionListOptions{Status: ExecutionFailed, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "other" {
		t.Fatalf("unexpected first page: %+v", got)
	}
	got, err = store.List(context.Background(), ExecutionListOptions{Status: ExecutionFailed, Limit: 1, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "newer" {
		t.Fatalf("unexpected second page: %+v", got)
	}
	got, err = store.List(context.Background(), ExecutionListOptions{Workflow: "orders", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "newer" || got[1].ID != "older" {
		t.Fatalf("unexpected workflow results: %+v", got)
	}
}

func TestNormalizeExecutionListOptionsBoundsInputs(t *testing.T) {
	for _, options := range []ExecutionListOptions{{Limit: 501}, {Limit: 1, Offset: -1}, {Status: "unknown", Limit: 1}} {
		if _, err := normalizeExecutionListOptions(options); err == nil {
			t.Fatalf("expected invalid options error for %+v", options)
		}
	}
	got, err := normalizeExecutionListOptions(ExecutionListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Limit != defaultExecutionListLimit {
		t.Fatalf("default limit=%d", got.Limit)
	}
}

func TestOpenFileStoreDoesNotCreateMissingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if _, err := OpenFileStore(dir); err == nil {
		t.Fatal("expected missing directory error")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("inspector created missing directory: %v", err)
	}
}

func TestOpenFileStoreDoesNotChangeDirectoryPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "executions")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileStore(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o750 {
		t.Fatalf("inspector changed directory permissions to %o", got)
	}
}
