package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/flowruntime/flowruntime/internal/engine"
	"github.com/flowruntime/flowruntime/internal/security"
)

type executionStoreCloser func()

func runExecutions(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: flow executions <list|show> [options]")
	}
	if args[0] != "list" && args[0] != "show" {
		return fmt.Errorf("unknown executions subcommand %q (expected list or show)", args[0])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store, closeStore, err := openExecutionQueryStore(ctx)
	if err != nil {
		return err
	}
	defer closeStore()
	if args[0] == "list" {
		return runExecutionList(ctx, store, args[1:])
	}
	return runExecutionShow(ctx, store, args[1:])
}

func openExecutionQueryStore(ctx context.Context) (engine.ExecutionQueryStore, executionStoreCloser, error) {
	dir := strings.TrimSpace(os.Getenv("FLOW_EXECUTION_STORE_DIR"))
	dsn := strings.TrimSpace(os.Getenv("FLOW_EXECUTION_STORE_DSN"))
	if dir != "" && dsn != "" {
		return nil, nil, fmt.Errorf("configure only one of FLOW_EXECUTION_STORE_DIR or FLOW_EXECUTION_STORE_DSN")
	}
	if dir == "" && dsn == "" {
		return nil, nil, fmt.Errorf("execution inspection requires FLOW_EXECUTION_STORE_DIR or FLOW_EXECUTION_STORE_DSN")
	}
	if dsn != "" {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			return nil, nil, fmt.Errorf("could not open configured PostgreSQL execution store")
		}
		if err := db.PingContext(ctx); err != nil {
			_ = db.Close()
			return nil, nil, fmt.Errorf("could not connect to configured PostgreSQL execution store")
		}
		store, err := engine.NewPostgresStore(db)
		if err != nil {
			_ = db.Close()
			return nil, nil, fmt.Errorf("could not initialize configured PostgreSQL execution store")
		}
		return store, func() { _ = db.Close() }, nil
	}
	store, err := engine.OpenFileStore(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("could not open configured file execution store: %s", security.RedactText(err.Error()))
	}
	return store, func() {}, nil
}

func runExecutionList(ctx context.Context, store engine.ExecutionQueryStore, args []string) error {
	flags := flag.NewFlagSet("flow executions list", flag.ContinueOnError)
	status := flags.String("status", "", "filter by status: running, interrupted, failed, completed")
	workflow := flags.String("workflow", "", "filter by workflow name")
	limit := flags.Int("limit", 50, "maximum records to return (1-500)")
	offset := flags.Int("offset", 0, "number of matching records to skip")
	format := flags.String("format", "text", "output format: text or json")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %s", strings.Join(flags.Args(), " "))
	}
	if *format != "text" && *format != "json" {
		return fmt.Errorf("unsupported output format %q (expected text or json)", *format)
	}
	options := engine.ExecutionListOptions{Status: engine.ExecutionStatus(*status), Workflow: strings.TrimSpace(*workflow), Limit: *limit, Offset: *offset}
	records, err := store.List(ctx, options)
	if err != nil {
		return fmt.Errorf("list execution records: %s", security.RedactText(err.Error()))
	}
	return writeExecutionList(os.Stdout, records, options, *format)
}

func runExecutionShow(ctx context.Context, store engine.ExecutionQueryStore, args []string) error {
	flags := flag.NewFlagSet("flow executions show", flag.ContinueOnError)
	id := flags.String("id", "", "execution ID (required)")
	format := flags.String("format", "text", "output format: text or json")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("use --id to specify the execution ID")
	}
	if strings.TrimSpace(*id) == "" {
		return fmt.Errorf("--id is required")
	}
	if *format != "text" && *format != "json" {
		return fmt.Errorf("unsupported output format %q (expected text or json)", *format)
	}
	record, err := store.Get(ctx, *id)
	if err != nil {
		if errors.Is(err, engine.ErrExecutionNotFound) {
			return fmt.Errorf("execution %q not found", *id)
		}
		return fmt.Errorf("load execution record: %s", security.RedactText(err.Error()))
	}
	return writeExecutionDetail(os.Stdout, buildExecutionDetail(record), *format)
}

type executionListOutput struct {
	Items  []executionListItem `json:"items"`
	Limit  int                 `json:"limit"`
	Offset int                 `json:"offset"`
	Filter executionListFilter `json:"filter"`
}

type executionListFilter struct {
	Status   string `json:"status,omitempty"`
	Workflow string `json:"workflow,omitempty"`
}

type executionListItem struct {
	ID             string    `json:"id"`
	Workflow       string    `json:"workflow"`
	Status         string    `json:"status"`
	CurrentStep    string    `json:"currentStep,omitempty"`
	CompletedSteps int       `json:"completedSteps"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	ErrorCode      string    `json:"errorCode,omitempty"`
}

type executionDetail struct {
	ID             string                `json:"id"`
	Workflow       string                `json:"workflow"`
	WorkflowHash   string                `json:"workflowHash,omitempty"`
	Status         string                `json:"status"`
	CreatedAt      time.Time             `json:"createdAt"`
	UpdatedAt      time.Time             `json:"updatedAt"`
	CurrentStep    string                `json:"currentStep,omitempty"`
	CompletedSteps []string              `json:"completedSteps"`
	Steps          []executionStepDetail `json:"steps"`
	ErrorCode      string                `json:"errorCode,omitempty"`
}

type executionStepDetail struct {
	ID         string     `json:"id"`
	Completed  bool       `json:"completed"`
	Skipped    bool       `json:"skipped,omitempty"`
	HTTPStatus int        `json:"httpStatus,omitempty"`
	Attempts   int        `json:"attempts,omitempty"`
	RetryAt    *time.Time `json:"retryAt,omitempty"`
	IsCurrent  bool       `json:"current,omitempty"`
}

func buildExecutionDetail(record engine.ExecutionRecord) executionDetail {
	detail := executionDetail{
		ID: record.ID, Workflow: record.WorkflowName, WorkflowHash: record.WorkflowHash,
		Status: string(record.Status), CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
		CurrentStep: record.CurrentStep, CompletedSteps: append([]string{}, record.CompletedSteps...),
		ErrorCode: safeInspectorErrorCode(record.Error),
	}
	completed := make(map[string]bool, len(record.CompletedSteps))
	for _, id := range record.CompletedSteps {
		completed[id] = true
	}
	ids := make(map[string]bool)
	for _, id := range record.CompletedSteps {
		ids[id] = true
	}
	for id := range record.Steps {
		ids[id] = true
	}
	for id := range record.Attempts {
		ids[id] = true
	}
	for id := range record.RetryAt {
		ids[id] = true
	}
	if record.CurrentStep != "" {
		ids[record.CurrentStep] = true
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	for _, id := range ordered {
		result := record.Steps[id]
		step := executionStepDetail{ID: id, Completed: completed[id], Skipped: result.Skipped, HTTPStatus: result.Status, Attempts: record.Attempts[id], IsCurrent: id == record.CurrentStep}
		if retryAt, ok := record.RetryAt[id]; ok && !retryAt.IsZero() {
			value := retryAt
			step.RetryAt = &value
		}
		detail.Steps = append(detail.Steps, step)
	}
	return detail
}

func safeInspectorErrorCode(value string) string {
	if value == "" {
		return ""
	}
	if !strings.HasPrefix(value, "FLOW_") {
		return "FLOW_INTERNAL_ERROR"
	}
	for _, r := range value {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return "FLOW_INTERNAL_ERROR"
		}
	}
	return value
}

func writeExecutionList(w io.Writer, records []engine.ExecutionRecord, options engine.ExecutionListOptions, format string) error {
	items := make([]executionListItem, 0, len(records))
	for _, record := range records {
		items = append(items, executionListItem{ID: record.ID, Workflow: record.WorkflowName, Status: string(record.Status), CurrentStep: record.CurrentStep, CompletedSteps: len(record.CompletedSteps), CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt, ErrorCode: safeInspectorErrorCode(record.Error)})
	}
	output := executionListOutput{Items: items, Limit: options.Limit, Offset: options.Offset, Filter: executionListFilter{Status: string(options.Status), Workflow: options.Workflow}}
	if format == "json" {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(output)
	}
	if _, err := fmt.Fprintf(w, "executions: %d (limit=%d offset=%d)\n", len(items), options.Limit, options.Offset); err != nil {
		return err
	}
	if len(items) == 0 {
		_, err := fmt.Fprintln(w, "no executions found")
		return err
	}
	for _, item := range items {
		line := fmt.Sprintf("- %q workflow=%q status=%s completedSteps=%d created=%s", item.ID, item.Workflow, item.Status, item.CompletedSteps, item.CreatedAt.UTC().Format(time.RFC3339))
		if item.CurrentStep != "" {
			line += fmt.Sprintf(" currentStep=%q", item.CurrentStep)
		}
		if item.ErrorCode != "" {
			line += " error=" + item.ErrorCode
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func writeExecutionDetail(w io.Writer, detail executionDetail, format string) error {
	if format == "json" {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(detail)
	}
	if _, err := fmt.Fprintf(w, "execution %q\nworkflow: %q\nstatus: %s\ncreated: %s\nupdated: %s\n", detail.ID, detail.Workflow, detail.Status, detail.CreatedAt.UTC().Format(time.RFC3339), detail.UpdatedAt.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if detail.WorkflowHash != "" {
		if _, err := fmt.Fprintln(w, "workflowHash:", detail.WorkflowHash); err != nil {
			return err
		}
	}
	if detail.CurrentStep != "" {
		if _, err := fmt.Fprintf(w, "currentStep: %q\n", detail.CurrentStep); err != nil {
			return err
		}
	}
	if detail.ErrorCode != "" {
		if _, err := fmt.Fprintln(w, "error:", detail.ErrorCode); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, "steps:"); err != nil {
		return err
	}
	for _, step := range detail.Steps {
		state := "pending"
		if step.Skipped {
			state = "skipped"
		} else if step.Completed {
			state = "completed"
		} else if step.IsCurrent {
			state = "in-progress"
		}
		line := fmt.Sprintf("  - %q: %s", step.ID, state)
		if step.HTTPStatus != 0 {
			line += fmt.Sprintf(" httpStatus=%d", step.HTTPStatus)
		}
		if step.Attempts != 0 {
			line += fmt.Sprintf(" attempts=%d", step.Attempts)
		}
		if step.RetryAt != nil {
			line += " retryAt=" + step.RetryAt.UTC().Format(time.RFC3339)
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	if len(detail.Steps) == 0 {
		if _, err := fmt.Fprintln(w, "  (no step checkpoints)"); err != nil {
			return err
		}
	}
	return nil
}
