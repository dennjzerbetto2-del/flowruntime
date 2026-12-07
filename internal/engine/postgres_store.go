package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PostgresStore implements a distributed execution journal using PostgreSQL.
// The caller owns db and must register a PostgreSQL database/sql driver.
type PostgresStore struct {
	db *sql.DB
}

var _ CoordinatedExecutionStore = (*PostgresStore)(nil)
var _ ExecutionQueryStore = (*PostgresStore)(nil)

func NewPostgresStore(db *sql.DB) (*PostgresStore, error) {
	if db == nil {
		return nil, fmt.Errorf("postgres execution store requires a non-nil database connection")
	}
	return &PostgresStore{db: db}, nil
}

// Migrate creates the execution journal and indexes. Run this as a deployment
// migration with a role that has DDL privileges; runtime workers need only DML.
func (s *PostgresStore) Migrate(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS flowruntime_executions (
			execution_id TEXT PRIMARY KEY,
			workflow_name TEXT NOT NULL,
			status TEXT NOT NULL,
			record JSONB NOT NULL,
			lease_owner TEXT,
			lease_until TIMESTAMPTZ,
			fencing_token BIGINT NOT NULL DEFAULT 0,
			created_at TIMESTAMPTZ NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS flowruntime_executions_recovery_idx
			ON flowruntime_executions (status, lease_until, created_at)`,
	}
	for _, statement := range statements {
		if _, err := s.db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create FlowRuntime execution schema: %w", err)
		}
	}
	return nil
}

func (s *PostgresStore) Create(ctx context.Context, record ExecutionRecord) error {
	data, err := marshalExecutionRecord(record)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO flowruntime_executions
    (execution_id, workflow_name, status, record, created_at, updated_at)
VALUES ($1, $2, $3, $4::jsonb, $5, $6)`,
		record.ID, record.WorkflowName, record.Status, string(data), record.CreatedAt, record.UpdatedAt)
	if isUniqueViolation(err) {
		return ErrExecutionExists
	}
	if err != nil {
		return fmt.Errorf("insert execution record: %w", err)
	}
	return nil
}

func (s *PostgresStore) CreateAndClaim(ctx context.Context, record ExecutionRecord, owner string, ttl time.Duration) (*ExecutionLease, error) {
	if strings.TrimSpace(owner) == "" || ttl < time.Millisecond {
		return nil, fmt.Errorf("lease owner and duration of at least 1ms are required")
	}
	data, err := marshalExecutionRecord(record)
	if err != nil {
		return nil, err
	}
	var lease ExecutionLease
	lease.ExecutionID = record.ID
	lease.Owner = owner
	err = s.db.QueryRowContext(ctx, `
INSERT INTO flowruntime_executions
    (execution_id, workflow_name, status, record, lease_owner, lease_until, fencing_token, created_at, updated_at)
VALUES ($1, $2, $3, $4::jsonb, $5, now() + ($6::double precision * interval '1 millisecond'), 1, $7, $8)
RETURNING fencing_token, lease_until`,
		record.ID, record.WorkflowName, record.Status, string(data), owner, float64(ttl.Milliseconds()), record.CreatedAt, record.UpdatedAt,
	).Scan(&lease.Token, &lease.ExpiresAt)
	if isUniqueViolation(err) {
		return nil, ErrExecutionExists
	}
	if err != nil {
		return nil, fmt.Errorf("create and claim execution: %w", err)
	}
	return &lease, nil
}

func (s *PostgresStore) Get(ctx context.Context, id string) (ExecutionRecord, error) {
	var data []byte
	if err := s.db.QueryRowContext(ctx, `SELECT record FROM flowruntime_executions WHERE execution_id = $1`, id).Scan(&data); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExecutionRecord{}, ErrExecutionNotFound
		}
		return ExecutionRecord{}, fmt.Errorf("load execution record: %w", err)
	}
	var record ExecutionRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return ExecutionRecord{}, fmt.Errorf("decode execution record: %w", err)
	}
	return record, nil
}

// Save is intentionally restricted to unclaimed rows. Claimed distributed
// executions must be checkpointed through SaveWithLease to enforce fencing.
func (s *PostgresStore) Save(ctx context.Context, record ExecutionRecord) error {
	data, err := marshalExecutionRecord(record)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE flowruntime_executions
SET workflow_name = $2, status = $3, record = $4::jsonb, updated_at = $5
WHERE execution_id = $1 AND lease_owner IS NULL`,
		record.ID, record.WorkflowName, record.Status, string(data), record.UpdatedAt)
	if err != nil {
		return fmt.Errorf("save execution record: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect saved execution rows: %w", err)
	}
	if count == 0 {
		var exists bool
		if checkErr := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM flowruntime_executions WHERE execution_id = $1)`, record.ID).Scan(&exists); checkErr != nil {
			return fmt.Errorf("check execution after save: %w", checkErr)
		}
		if !exists {
			return ErrExecutionNotFound
		}
		return ErrExecutionLeaseHeld
	}
	return nil
}

func (s *PostgresStore) ListRecoverable(ctx context.Context) ([]ExecutionRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT record FROM flowruntime_executions
WHERE status IN ('running', 'interrupted')
  AND (lease_owner IS NULL OR lease_until IS NULL OR lease_until <= now())
ORDER BY created_at`)
	if err != nil {
		return nil, fmt.Errorf("list recoverable executions: %w", err)
	}
	defer rows.Close()
	var records []ExecutionRecord
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, fmt.Errorf("read recoverable execution: %w", err)
		}
		var record ExecutionRecord
		if err := json.Unmarshal(data, &record); err != nil {
			return nil, fmt.Errorf("decode recoverable execution: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recoverable executions: %w", err)
	}
	return records, nil
}

func (s *PostgresStore) List(ctx context.Context, options ExecutionListOptions) ([]ExecutionRecord, error) {
	options, err := normalizeExecutionListOptions(options)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT record FROM flowruntime_executions
WHERE ($1 = '' OR status = $1)
  AND ($2 = '' OR workflow_name = $2)
ORDER BY created_at DESC, execution_id DESC
LIMIT $3 OFFSET $4`, string(options.Status), options.Workflow, options.Limit, options.Offset)
	if err != nil {
		return nil, fmt.Errorf("list execution records: %w", err)
	}
	defer rows.Close()
	records := make([]ExecutionRecord, 0)
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, fmt.Errorf("read execution record: %w", err)
		}
		var record ExecutionRecord
		if err := json.Unmarshal(data, &record); err != nil {
			return nil, fmt.Errorf("decode execution record: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate execution records: %w", err)
	}
	return records, nil
}

func (s *PostgresStore) Claim(ctx context.Context, id, owner string, ttl time.Duration) (ExecutionLease, error) {
	if strings.TrimSpace(owner) == "" || ttl < time.Millisecond {
		return ExecutionLease{}, fmt.Errorf("lease owner and duration of at least 1ms are required")
	}
	lease := ExecutionLease{ExecutionID: id, Owner: owner}
	err := s.db.QueryRowContext(ctx, `
UPDATE flowruntime_executions
SET lease_owner = $2,
    lease_until = now() + ($3::double precision * interval '1 millisecond'),
    fencing_token = fencing_token + 1
WHERE execution_id = $1
  AND status <> 'completed'
  AND (lease_owner IS NULL OR lease_until IS NULL OR lease_until <= now())
RETURNING fencing_token, lease_until`, id, owner, float64(ttl.Milliseconds())).Scan(&lease.Token, &lease.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		var status string
		if checkErr := s.db.QueryRowContext(ctx, `SELECT status FROM flowruntime_executions WHERE execution_id = $1`, id).Scan(&status); errors.Is(checkErr, sql.ErrNoRows) {
			return ExecutionLease{}, ErrExecutionNotFound
		} else if checkErr != nil {
			return ExecutionLease{}, fmt.Errorf("check execution before claim: %w", checkErr)
		}
		if status == string(ExecutionCompleted) {
			return ExecutionLease{}, ErrExecutionAlreadyCompleted
		}
		return ExecutionLease{}, ErrExecutionLeaseHeld
	}
	if err != nil {
		return ExecutionLease{}, fmt.Errorf("claim execution lease: %w", err)
	}
	return lease, nil
}

func (s *PostgresStore) Renew(ctx context.Context, lease ExecutionLease, ttl time.Duration) (ExecutionLease, error) {
	if ttl < time.Millisecond {
		return ExecutionLease{}, fmt.Errorf("lease duration must be at least 1ms")
	}
	updated := lease
	err := s.db.QueryRowContext(ctx, `
UPDATE flowruntime_executions
SET lease_until = now() + ($4::double precision * interval '1 millisecond')
WHERE execution_id = $1 AND lease_owner = $2 AND fencing_token = $3 AND lease_until > now()
RETURNING lease_until`, lease.ExecutionID, lease.Owner, lease.Token, float64(ttl.Milliseconds())).Scan(&updated.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ExecutionLease{}, ErrExecutionLeaseLost
	}
	if err != nil {
		return ExecutionLease{}, fmt.Errorf("renew execution lease: %w", err)
	}
	return updated, nil
}

func (s *PostgresStore) Release(ctx context.Context, lease ExecutionLease) error {
	result, err := s.db.ExecContext(ctx, `
UPDATE flowruntime_executions
SET lease_owner = NULL, lease_until = NULL
WHERE execution_id = $1 AND lease_owner = $2 AND fencing_token = $3`, lease.ExecutionID, lease.Owner, lease.Token)
	if err != nil {
		return fmt.Errorf("release execution lease: %w", err)
	}
	return requireOneRow(result, ErrExecutionLeaseLost)
}

func (s *PostgresStore) SaveWithLease(ctx context.Context, record ExecutionRecord, lease ExecutionLease) error {
	if record.ID != lease.ExecutionID {
		return fmt.Errorf("execution record ID does not match lease")
	}
	data, err := marshalExecutionRecord(record)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE flowruntime_executions
SET workflow_name = $4, status = $5, record = $6::jsonb, updated_at = $7
WHERE execution_id = $1 AND lease_owner = $2 AND fencing_token = $3 AND lease_until > now()`,
		lease.ExecutionID, lease.Owner, lease.Token, record.WorkflowName, record.Status, string(data), record.UpdatedAt)
	if err != nil {
		return fmt.Errorf("save fenced execution checkpoint: %w", err)
	}
	return requireOneRow(result, ErrExecutionLeaseLost)
}

func marshalExecutionRecord(record ExecutionRecord) ([]byte, error) {
	if strings.TrimSpace(record.ID) == "" {
		return nil, fmt.Errorf("execution record ID must not be empty")
	}
	data, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("encode execution record: %w", err)
	}
	return data, nil
}

func requireOneRow(result sql.Result, zeroRows error) error {
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect affected rows: %w", err)
	}
	if count == 0 {
		return zeroRows
	}
	return nil
}

// PostgreSQL unique_violation has SQLSTATE 23505. Avoid a hard dependency on a
// specific database/sql driver by recognizing the standard error interface.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var state interface{ SQLState() string }
	return errors.As(err, &state) && state.SQLState() == "23505"
}
