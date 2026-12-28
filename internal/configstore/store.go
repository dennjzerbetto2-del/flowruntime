// Package configstore persists editable and published configuration bundles.
package configstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/flowruntime/flowruntime/internal/config"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

var (
	ErrNotFound = errors.New("configuration not found")
	ErrConflict = errors.New("configuration revision conflict")
)

type Snapshot struct {
	Revision int64         `json:"revision"`
	Bundle   config.Bundle `json:"bundle"`
}

type State struct {
	Draft           Snapshot `json:"draft"`
	Active          Snapshot `json:"active"`
	AppliedRevision int64    `json:"appliedRevision,omitempty"`
}

type Store interface {
	Get(context.Context, string) (State, error)
	Init(context.Context, string, config.Bundle) (State, error)
	Save(context.Context, string, int64, config.Bundle) (State, error)
	Activate(context.Context, string, int64) (State, error)
	Close() error
}

type sqlStore struct{ db *sql.DB }

const schema = `CREATE TABLE IF NOT EXISTS flowruntime_config_catalog (
 catalog_key TEXT PRIMARY KEY NOT NULL,
 draft_revision BIGINT NOT NULL CHECK (draft_revision >= 1),
 active_revision BIGINT NOT NULL CHECK (active_revision >= 1 AND active_revision <= draft_revision),
 draft_bundle TEXT NOT NULL,
 active_bundle TEXT NOT NULL
)`

const fields = "draft_revision, draft_bundle, active_revision, active_bundle"

// OpenSQLite opens a configuration database at a filesystem path or at :memory:.
func OpenSQLite(ctx context.Context, path string) (Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("SQLite configuration path is required")
	}
	dsn := path
	if path != ":memory:" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve SQLite configuration path: %w", err)
		}
		// SQLite's default create mode may expose raw configuration after a
		// permissive umask. Provision the file no more permissively than 0600;
		// existing databases are deliberately left as-is.
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			if err := f.Close(); err != nil {
				return nil, fmt.Errorf("close newly created configuration database: %w", err)
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("create configuration database: %w", err)
		}
		filePath := filepath.ToSlash(abs)
		if !strings.HasPrefix(filePath, "/") {
			filePath = "/" + filePath
		}
		uri := url.URL{Scheme: "file", Path: filePath, RawQuery: "_pragma=busy_timeout%285000%29"}
		dsn = uri.String()
	}
	return open(ctx, "sqlite", dsn)
}

func OpenPostgres(ctx context.Context, dsn string) (Store, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("PostgreSQL configuration connection string is required")
	}
	return open(ctx, "pgx", dsn)
}

func open(ctx context.Context, driver, dsn string) (Store, error) {
	db, err := sql.Open(driver, dsn)
	if err != nil {
		if driver == "pgx" {
			return nil, errors.New("invalid PostgreSQL configuration connection settings")
		}
		return nil, fmt.Errorf("open configuration store: %w", err)
	}
	if driver == "sqlite" {
		// A memory database lives on its sole connection. With files, this also
		// serializes local writers; busy_timeout handles other processes.
		db.SetMaxOpenConns(1)
	}
	var migrateErr error
	if driver == "pgx" {
		migrateErr = migratePostgres(ctx, db)
	} else {
		_, migrateErr = db.ExecContext(ctx, schema)
	}
	if migrateErr != nil {
		_ = db.Close()
		if driver == "pgx" {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// Connection and authentication errors may include DSN data.
			return nil, errors.New("initialize PostgreSQL configuration store: check connection settings and catalog permissions")
		}
		return nil, fmt.Errorf("initialize configuration store: %w", migrateErr)
	}
	return &sqlStore{db: db}, nil
}

func migratePostgres(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize initialization across instances: IF NOT EXISTS alone does
	// not prevent PostgreSQL catalog conflicts on concurrent CREATE TABLE.
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(6811720383572900685)"); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT to_regclass('flowruntime_config_catalog') IS NOT NULL").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *sqlStore) Close() error { return s.db.Close() }

func (s *sqlStore) Get(ctx context.Context, key string) (State, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT "+fields+" FROM flowruntime_config_catalog WHERE catalog_key = $1", key))
}

func (s *sqlStore) Init(ctx context.Context, key string, b config.Bundle) (State, error) {
	if err := config.ValidateBundle(b); err != nil {
		return State{}, fmt.Errorf("invalid configuration bundle: %w", err)
	}
	payload, err := json.Marshal(b)
	if err != nil {
		return State{}, fmt.Errorf("encode configuration bundle: %w", err)
	}
	state, err := scan(s.db.QueryRowContext(ctx, `INSERT INTO flowruntime_config_catalog
  (catalog_key, draft_revision, active_revision, draft_bundle, active_bundle)
  VALUES ($1, 1, 1, $2, $3) ON CONFLICT(catalog_key) DO NOTHING RETURNING `+fields,
		key, string(payload), string(payload)))
	if errors.Is(err, ErrNotFound) {
		return s.Get(ctx, key)
	}
	return state, err
}

func (s *sqlStore) Save(ctx context.Context, key string, revision int64, b config.Bundle) (State, error) {
	if err := config.ValidateBundle(b); err != nil {
		return State{}, fmt.Errorf("invalid configuration bundle: %w", err)
	}
	payload, err := json.Marshal(b)
	if err != nil {
		return State{}, fmt.Errorf("encode configuration bundle: %w", err)
	}
	return s.compareAndSwap(ctx, key, s.db.QueryRowContext(ctx, `UPDATE flowruntime_config_catalog
   SET draft_bundle = $1, draft_revision = draft_revision + 1
   WHERE catalog_key = $2 AND draft_revision = $3 RETURNING `+fields, string(payload), key, revision))
}

func (s *sqlStore) Activate(ctx context.Context, key string, revision int64) (State, error) {
	return s.compareAndSwap(ctx, key, s.db.QueryRowContext(ctx, `UPDATE flowruntime_config_catalog
   SET active_bundle = draft_bundle, active_revision = draft_revision
   WHERE catalog_key = $1 AND draft_revision = $2 RETURNING `+fields, key, revision))
}

func (s *sqlStore) compareAndSwap(ctx context.Context, key string, row *sql.Row) (State, error) {
	state, err := scan(row)
	if !errors.Is(err, ErrNotFound) {
		return state, err
	}
	var existing int64
	if err := s.db.QueryRowContext(ctx, `SELECT draft_revision FROM flowruntime_config_catalog
   WHERE catalog_key = $1`, key).Scan(&existing); errors.Is(err, sql.ErrNoRows) {
		return State{}, ErrNotFound
	} else if err != nil {
		return State{}, fmt.Errorf("check configuration revision: %w", err)
	}
	return State{}, ErrConflict
}

func scan(row *sql.Row) (State, error) {
	var state State
	var draft, active []byte
	if err := row.Scan(&state.Draft.Revision, &draft, &state.Active.Revision, &active); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return State{}, ErrNotFound
		}
		return State{}, fmt.Errorf("read configuration state: %w", err)
	}
	if err := json.Unmarshal(draft, &state.Draft.Bundle); err != nil {
		return State{}, fmt.Errorf("decode draft configuration bundle: %w", err)
	}
	if err := json.Unmarshal(active, &state.Active.Bundle); err != nil {
		return State{}, fmt.Errorf("decode active configuration bundle: %w", err)
	}
	if err := config.ValidateBundle(state.Draft.Bundle); err != nil {
		return State{}, errors.New("stored draft bundle is invalid")
	}
	if err := config.ValidateBundle(state.Active.Bundle); err != nil {
		return State{}, errors.New("stored active bundle is invalid")
	}
	return state, nil
}
