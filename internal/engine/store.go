package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flowruntime/flowruntime/internal/expr"
)

var (
	ErrExecutionNotFound = errors.New("execution not found")
	ErrExecutionExists   = errors.New("execution already exists")
)

type ExecutionStatus string

const (
	ExecutionRunning     ExecutionStatus = "running"
	ExecutionInterrupted ExecutionStatus = "interrupted"
	ExecutionFailed      ExecutionStatus = "failed"
	ExecutionCompleted   ExecutionStatus = "completed"
)

// ExecutionRecord is the durable journal for one workflow execution.
// Request and step bodies must be JSON-serializable when persistence is enabled.
type ExecutionRecord struct {
	ID             string                     `json:"id"`
	WorkflowName   string                     `json:"workflowName"`
	WorkflowHash   string                     `json:"workflowHash"`
	Status         ExecutionStatus            `json:"status"`
	Request        expr.Request               `json:"request"`
	Steps          map[string]expr.StepResult `json:"steps"`
	Result         *Response                  `json:"result,omitempty"`
	CompletedSteps []string                   `json:"completedSteps"`
	CurrentStep    string                     `json:"currentStep,omitempty"`
	Attempts       map[string]int             `json:"attempts,omitempty"`
	RetryAt        map[string]time.Time       `json:"retryAt,omitempty"`
	Error          string                     `json:"error,omitempty"`
	CreatedAt      time.Time                  `json:"createdAt"`
	UpdatedAt      time.Time                  `json:"updatedAt"`
}

// ExecutionStore persists workflow execution journals. Implementations used by
// multiple runtime replicas must provide cross-process atomic updates/locking.
type ExecutionStore interface {
	Create(context.Context, ExecutionRecord) error
	Get(context.Context, string) (ExecutionRecord, error)
	Save(context.Context, ExecutionRecord) error
	ListRecoverable(context.Context) ([]ExecutionRecord, error)
}

// ExecutionListOptions bounds and filters read-only execution inspection.
type ExecutionListOptions struct {
	Status   ExecutionStatus
	Workflow string
	Limit    int
	Offset   int
}

// ExecutionQueryStore is an optional read-only query capability used by the
// CLI inspector. It is separate from ExecutionStore to preserve compatibility
// with custom store implementations.
type ExecutionQueryStore interface {
	Get(context.Context, string) (ExecutionRecord, error)
	List(context.Context, ExecutionListOptions) ([]ExecutionRecord, error)
}

const (
	defaultExecutionListLimit = 50
	maxExecutionListLimit     = 500
)

func normalizeExecutionListOptions(options ExecutionListOptions) (ExecutionListOptions, error) {
	if options.Limit == 0 {
		options.Limit = defaultExecutionListLimit
	}
	if options.Limit < 1 || options.Limit > maxExecutionListLimit {
		return options, fmt.Errorf("execution list limit must be between 1 and %d", maxExecutionListLimit)
	}
	if options.Offset < 0 {
		return options, fmt.Errorf("execution list offset must not be negative")
	}
	options.Workflow = strings.TrimSpace(options.Workflow)
	if options.Status != "" && options.Status != ExecutionRunning && options.Status != ExecutionInterrupted && options.Status != ExecutionFailed && options.Status != ExecutionCompleted {
		return options, fmt.Errorf("unsupported execution status %q", options.Status)
	}
	return options, nil
}

// FileStore is a durable, single-process store intended for local development
// and single-replica deployments. It uses atomic file replacement but does not
// provide cross-process locking; use a database-backed ExecutionStore for HA.
type FileStore struct {
	dir string
	mu  sync.Mutex
}

var _ ExecutionQueryStore = (*FileStore)(nil)

func OpenFileStore(dir string) (*FileStore, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("execution store directory must not be empty")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("inspect execution store directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("execution store path is not a directory")
	}
	return &FileStore{dir: dir}, nil
}

func NewFileStore(dir string) (*FileStore, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("execution store directory must not be empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create execution store directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("restrict execution store directory permissions: %w", err)
	}
	return &FileStore{dir: dir}, nil
}

func (s *FileStore) Create(ctx context.Context, record ExecutionRecord) error {
	if strings.TrimSpace(record.ID) == "" {
		return fmt.Errorf("execution record ID must not be empty")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.recordPath(record.ID)
	if _, err := os.Stat(path); err == nil {
		return ErrExecutionExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect execution record: %w", err)
	}
	return s.writeRecord(path, record)
}

func (s *FileStore) Get(ctx context.Context, id string) (ExecutionRecord, error) {
	if err := ctx.Err(); err != nil {
		return ExecutionRecord{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.recordPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return ExecutionRecord{}, ErrExecutionNotFound
	}
	if err != nil {
		return ExecutionRecord{}, fmt.Errorf("read execution record: %w", err)
	}
	var record ExecutionRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return ExecutionRecord{}, fmt.Errorf("decode execution record: %w", err)
	}
	return record, nil
}

func (s *FileStore) Save(ctx context.Context, record ExecutionRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.recordPath(record.ID)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return ErrExecutionNotFound
	} else if err != nil {
		return fmt.Errorf("inspect execution record: %w", err)
	}
	return s.writeRecord(path, record)
}

func (s *FileStore) ListRecoverable(ctx context.Context) ([]ExecutionRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("list execution records: %w", err)
	}
	records := make([]ExecutionRecord, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("read execution record %q: %w", entry.Name(), readErr)
		}
		var record ExecutionRecord
		if err := json.Unmarshal(data, &record); err != nil {
			return nil, fmt.Errorf("decode execution record %q: %w", entry.Name(), err)
		}
		if record.Status == ExecutionRunning || record.Status == ExecutionInterrupted {
			records = append(records, record)
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].CreatedAt.Before(records[j].CreatedAt) })
	return records, nil
}

func (s *FileStore) List(ctx context.Context, options ExecutionListOptions) ([]ExecutionRecord, error) {
	options, err := normalizeExecutionListOptions(options)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("list execution records: %w", err)
	}
	records := make([]ExecutionRecord, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, readErr := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("read execution record: %w", readErr)
		}
		var record ExecutionRecord
		if err := json.Unmarshal(data, &record); err != nil {
			return nil, fmt.Errorf("decode execution record: %w", err)
		}
		if options.Status != "" && record.Status != options.Status {
			continue
		}
		if options.Workflow != "" && record.WorkflowName != options.Workflow {
			continue
		}
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].ID > records[j].ID
		}
		return records[i].CreatedAt.After(records[j].CreatedAt)
	})
	if options.Offset >= len(records) {
		return []ExecutionRecord{}, nil
	}
	end := len(records)
	if options.Limit < len(records)-options.Offset {
		end = options.Offset + options.Limit
	}
	return records[options.Offset:end], nil
}

func (s *FileStore) recordPath(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:])+".json")
}

func (s *FileStore) writeRecord(path string, record ExecutionRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode execution record: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, ".execution-*.tmp")
	if err != nil {
		return fmt.Errorf("create execution checkpoint: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set execution checkpoint permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write execution checkpoint: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync execution checkpoint: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close execution checkpoint: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("commit execution checkpoint: %w", err)
	}
	if dir, err := os.Open(s.dir); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
