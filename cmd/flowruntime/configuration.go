package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flowruntime/flowruntime/internal/compiler"
	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/configstore"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/monitor"
)

// openConfigStore is deliberately separate from the execution/checkpoint store.
func openConfigStore(ctx context.Context, sqlitePath, postgresDSN, key string) (configstore.Store, string, error) {
	sqlitePath = strings.TrimSpace(sqlitePath)
	postgresDSN = strings.TrimSpace(postgresDSN)
	key = strings.TrimSpace(key)
	if sqlitePath == "" && postgresDSN == "" {
		return nil, "", nil
	}
	if sqlitePath != "" && postgresDSN != "" {
		return nil, "", errors.New("configure only one of FLOW_CONFIG_STORE_SQLITE or FLOW_CONFIG_STORE_DSN")
	}
	if key == "" {
		key = "default"
	}
	if len(key) > 128 || strings.IndexFunc(key, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r))
	}) >= 0 {
		return nil, "", errors.New("FLOW_CONFIG_STORE_KEY must contain only letters, digits, dot, underscore or hyphen (max 128)")
	}
	var store configstore.Store
	var err error
	if sqlitePath != "" {
		store, err = configstore.OpenSQLite(ctx, sqlitePath)
	} else {
		store, err = configstore.OpenPostgres(ctx, postgresDSN)
	}
	if err != nil {
		// Database connection errors can embed DSN or credential details.
		return nil, "", errors.New("could not initialize configuration store; check database connection and schema permissions")
	}
	return store, key, nil
}

func loadInitialConfig(ctx context.Context, path string, store configstore.Store, key string) (*config.Config, *ir.Program, int64, error) {
	if store == nil {
		cfg, err := config.LoadFile(path)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("configuration error: %w", err)
		}
		p, err := compiler.Compile(cfg)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("workflow compilation error: %w", err)
		}
		return cfg, p, 0, nil
	}

	state, err := store.Get(ctx, key)
	if errors.Is(err, configstore.ErrNotFound) {
		bundle, readErr := config.ReadBundle(path)
		if readErr != nil {
			return nil, nil, 0, fmt.Errorf("configuration seed error: %w", readErr)
		}
		// Do not publish an invalid seed. Init also handles concurrent startup.
		cfg, loadErr := config.LoadBundle(bundle, filepath.Dir(path))
		if loadErr != nil {
			return nil, nil, 0, fmt.Errorf("configuration seed error: %w", loadErr)
		}
		if _, compileErr := compiler.Compile(cfg); compileErr != nil {
			return nil, nil, 0, fmt.Errorf("configuration seed compilation error: %w", compileErr)
		}
		state, err = store.Init(ctx, key, bundle)
	}
	if err != nil {
		return nil, nil, 0, errors.New("could not read or initialize stored configuration")
	}
	cfg, err := config.LoadBundle(state.Active.Bundle, filepath.Dir(path))
	if err != nil {
		return nil, nil, 0, fmt.Errorf("active stored configuration invalid: %w", err)
	}
	p, err := compiler.Compile(cfg)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("active stored configuration compilation error: %w", err)
	}
	return cfg, p, state.Active.Revision, nil
}

type appliedConfiguration struct {
	revision int64
	program  *ir.Program
	handler  http.Handler
}

// configurationManager serializes local edits/reloads. The DB protects
// concurrent editors across processes with optimistic revisions. A request
// captures one immutable handler, so existing calls finish on their old flow.
type configurationManager struct {
	store          configstore.Store
	key            string
	baseDir        string
	monitor        *monitor.Monitor
	buildHandler   func(*ir.Program) http.Handler
	executionStore bool
	mu             sync.Mutex
	applied        atomic.Pointer[appliedConfiguration]
}

func newConfigurationManager(store configstore.Store, key, baseDir string, revision int64, program *ir.Program,
	console *monitor.Monitor, buildHandler func(*ir.Program) http.Handler, executionStore bool) *configurationManager {
	m := &configurationManager{store: store, key: key, baseDir: baseDir, monitor: console,
		buildHandler: buildHandler, executionStore: executionStore}
	m.applied.Store(&appliedConfiguration{revision, program, buildHandler(program)})
	return m
}

func (m *configurationManager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.applied.Load().handler.ServeHTTP(w, r)
}

func (m *configurationManager) localState(state configstore.State) configstore.State {
	state.AppliedRevision = m.applied.Load().revision
	return state
}

func (m *configurationManager) State(ctx context.Context) (configstore.State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	state, err := m.store.Get(ctx, m.key)
	return m.localState(state), err
}

func (m *configurationManager) Save(ctx context.Context, revision int64, bundle config.Bundle) (configstore.State, error) {
	if err := config.ValidateBundle(bundle); err != nil {
		return configstore.State{}, monitor.ErrInvalidConfig
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	state, err := m.store.Save(ctx, m.key, revision, bundle)
	return m.localState(state), err
}

func (m *configurationManager) Reload(ctx context.Context, revision int64) (configstore.State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	state, err := m.store.Get(ctx, m.key)
	if err != nil {
		return configstore.State{}, err
	}
	if state.Draft.Revision != revision {
		return configstore.State{}, configstore.ErrConflict
	}
	// Checkpoint recovery currently resolves a fixed workflow registry. Do not
	// silently strand or resume persisted executions using a changed definition.
	if m.executionStore {
		return configstore.State{}, monitor.ErrReloadExecutionStore
	}
	cfg, err := config.LoadBundle(state.Draft.Bundle, m.baseDir)
	if err != nil {
		return configstore.State{}, sourceDiagnostic(err, state.Draft.Bundle, m.baseDir)
	}
	program, err := compiler.Compile(cfg)
	if err != nil {
		return configstore.State{}, sourceDiagnostic(err, state.Draft.Bundle, m.baseDir)
	}
	current := m.applied.Load()
	// The engine, transport, concurrency budgets, service identity and listener
	// are startup resources. Hot reload changes workflows/endpoints only.
	if !sameDeployment(current.program, program) {
		return configstore.State{}, monitor.ErrReloadDeployment
	}
	next := &appliedConfiguration{revision, program, m.buildHandler(program)}
	// Commit the exact validated draft revision before switching traffic. A
	// competing save makes this CAS fail, leaving the old handler untouched.
	activated, err := m.store.Activate(ctx, m.key, revision)
	if err != nil {
		return configstore.State{}, err
	}
	m.applied.Store(next)
	if m.monitor != nil {
		m.monitor.UpdateDefinition(program, cfg.FlowFiles)
	}
	return m.localState(activated), nil
}

// Only expose a source location if it identifies a file in the user's bundle.
// Parser messages and expanded values are never sent through the editor API.
func sourceDiagnostic(err error, bundle config.Bundle, baseDir string) error {
	base, absErr := filepath.Abs(baseDir)
	if absErr != nil {
		return monitor.ErrInvalidConfig
	}
	base, absErr = filepath.EvalSymlinks(base)
	if absErr != nil {
		return monitor.ErrInvalidConfig
	}
	for name := range bundle.Files {
		pattern := regexp.MustCompile(regexp.QuoteMeta(filepath.Join(base, filepath.FromSlash(name))) + `:(\d+):(\d+):`)
		if match := pattern.FindStringSubmatch(err.Error()); len(match) == 3 {
			line, lerr := strconv.Atoi(match[1])
			column, cerr := strconv.Atoi(match[2])
			if lerr == nil && cerr == nil && line > 0 && column > 0 {
				return monitor.ConfigDiagnostic{File: name, Line: line, Column: column}
			}
		}
	}
	return monitor.ErrInvalidConfig
}

func sameDeployment(a, b *ir.Program) bool {
	return a.Service == b.Service && a.Version == b.Version && a.Address == b.Address &&
		a.Runtime == b.Runtime && reflect.DeepEqual(a.Dependencies, b.Dependencies)
}

func configuredConfigStore(ctx context.Context) (configstore.Store, string, error) {
	return openConfigStore(ctx, os.Getenv("FLOW_CONFIG_STORE_SQLITE"), os.Getenv("FLOW_CONFIG_STORE_DSN"), os.Getenv("FLOW_CONFIG_STORE_KEY"))
}
