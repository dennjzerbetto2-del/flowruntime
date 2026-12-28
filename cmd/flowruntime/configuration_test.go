package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/configstore"
	"github.com/flowruntime/flowruntime/internal/engine"
	"github.com/flowruntime/flowruntime/internal/httpserver"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/monitor"
)

const configRoot = "apiVersion: flowruntime/v0.1\nservice: {name: demo, version: 1.0.0}\nflowFiles: [status.yaml]\n"
const configFlow = "endpoints:\n  - method: GET\n    path: /status\n    response: {body: old}\n"

func seededCatalog(t *testing.T) (configstore.Store, string, string, *ir.Program) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "flow.yaml")
	if err := os.WriteFile(path, []byte(configRoot), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "status.yaml"), []byte(configFlow), 0600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "catalog.sqlite")
	store, err := configstore.OpenSQLite(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	_, p, rev, err := loadInitialConfig(context.Background(), path, store, "test")
	if err != nil || rev != 1 {
		t.Fatalf("seed revision %d: %v", rev, err)
	}
	return store, db, path, p
}

func TestConfigurationDraftReloadAndRestart(t *testing.T) {
	store, db, path, program := seededCatalog(t)
	ctx := context.Background()
	eng := engine.New(nil, nil)
	console, err := monitor.New(program, 20, "test-monitor-password")
	if err != nil {
		t.Fatal(err)
	}
	manager := newConfigurationManager(store, "test", filepath.Dir(path), 1, program, console,
		func(p *ir.Program) http.Handler { return httpserver.NewWithMonitor(p, eng, nil, console) }, false)
	call := func(route string, want int, body string) {
		t.Helper()
		w := httptest.NewRecorder()
		manager.ServeHTTP(w, httptest.NewRequest(http.MethodGet, route, nil))
		if w.Code != want || (body != "" && !strings.Contains(w.Body.String(), body)) {
			t.Fatalf("%s: %d %s", route, w.Code, w.Body.String())
		}
	}
	call("/status", 200, "old")
	state, _ := manager.State(ctx)
	invalid := state.Draft.Bundle.Clone()
	invalid.Files["status.yaml"] = "endpoints:\n  - notAValidField: true\n"
	state, err = manager.Save(ctx, 1, invalid)
	if err != nil || state.Draft.Revision != 2 || state.Active.Revision != 1 || state.AppliedRevision != 1 {
		t.Fatalf("draft save: revs %+v, %v", state, err)
	}
	if _, err := manager.Reload(ctx, 2); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Fatalf("invalid reload error: %v", err)
	}
	call("/status", 200, "old")
	changed := state.Draft.Bundle.Clone()
	changed.Files["status.yaml"] = strings.ReplaceAll(configFlow, "old", "new")
	changed.Files["another.yaml"] = "endpoints:\n  - method: GET\n    path: /another\n    response: {body: added}\n"
	changed.Files["flow.yaml"] = strings.Replace(configRoot, "[status.yaml]", "[status.yaml, another.yaml]", 1)
	state, err = manager.Save(ctx, 2, changed)
	if err != nil || state.Draft.Revision != 3 {
		t.Fatal(err)
	}
	if _, err := manager.Reload(ctx, 2); !errors.Is(err, configstore.ErrConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	call("/another", 404, "")
	state, err = manager.Reload(ctx, 3)
	if err != nil || state.Active.Revision != 3 || state.AppliedRevision != 3 {
		t.Fatalf("activation: %+v %v", state, err)
	}
	call("/status", 200, "new")
	call("/another", 200, "added")
	if console.Snapshot().Total != 5 {
		t.Fatal("monitor history was reset on reload")
	}
	def := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/flows", nil)
	req.SetBasicAuth("monitor", "test-monitor-password")
	console.ServeHTTP(def, req)
	if !strings.Contains(def.Body.String(), "/another") {
		t.Fatal("monitor definition was not updated")
	}

	// Save a different, unactivated draft. Restart must load active revision,
	// and must not read the initial YAML file again.
	changed.Files["status.yaml"] = strings.ReplaceAll(configFlow, "old", "unactivated")
	if _, err := manager.Save(ctx, 3, changed); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := configstore.OpenSQLite(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	_, restarted, rev, err := loadInitialConfig(ctx, path, reopened, "test")
	if err != nil || rev != 3 {
		t.Fatalf("restart revision %d: %v", rev, err)
	}
	if got := restarted.Endpoints[0].Workflow.Response.Body; got != "new" {
		t.Fatalf("restart used draft or disk rather than active: %v", got)
	}
}

func TestConfigurationReloadKeepsInflightSnapshot(t *testing.T) {
	store, _, path, program := seededCatalog(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	manager := newConfigurationManager(store, "test", filepath.Dir(path), 1, program, nil,
		func(p *ir.Program) http.Handler {
			body := p.Endpoints[0].Workflow.Response.Body.(string)
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if body == "old" {
					close(entered)
					<-release
				}
				_, _ = io.WriteString(w, body)
			})
		}, false)
	defer close(release)
	old := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { manager.ServeHTTP(old, httptest.NewRequest(http.MethodGet, "/status", nil)); close(done) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("old request did not start")
	}
	state, _ := manager.State(ctx)
	bundle := state.Draft.Bundle.Clone()
	bundle.Files["status.yaml"] = strings.ReplaceAll(configFlow, "old", "new")
	if _, err := manager.Save(ctx, 1, bundle); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Reload(ctx, 2); err != nil {
		t.Fatal(err)
	}
	next := httptest.NewRecorder()
	manager.ServeHTTP(next, httptest.NewRequest(http.MethodGet, "/status", nil))
	if next.Body.String() != "new" {
		t.Fatal("new request did not see new revision")
	}
	// Release the old request without closing the channel twice.
	release <- struct{}{}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("old request did not finish")
	}
	if old.Body.String() != "old" {
		t.Fatal("in-flight request changed revision")
	}
}

func TestConfigurationReloadRejectsDeploymentChangesAndExecutionStore(t *testing.T) {
	store, _, path, p := seededCatalog(t)
	ctx := context.Background()
	handler := func(*ir.Program) http.Handler { return http.NotFoundHandler() }
	m := newConfigurationManager(store, "test", filepath.Dir(path), 1, p, nil, handler, false)
	state, _ := m.State(ctx)
	bundle := state.Draft.Bundle.Clone()
	bundle.Files["flow.yaml"] = configRoot + "server: {address: ':9191'}\n"
	if _, err := m.Save(ctx, 1, bundle); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Reload(ctx, 2); !errors.Is(err, monitor.ErrReloadDeployment) {
		t.Fatalf("want deployment rejection: %v", err)
	}
	m = newConfigurationManager(store, "test", filepath.Dir(path), 1, p, nil, handler, true)
	if _, err := m.Reload(ctx, 2); !errors.Is(err, monitor.ErrReloadExecutionStore) {
		t.Fatalf("want recovery protection: %v", err)
	}
	state, _ = m.State(ctx)
	if state.Active.Revision != 1 || state.AppliedRevision != 1 {
		t.Fatal("failed reload changed active revision")
	}
}

func TestConfigurationSourceDiagnosticDoesNotExposeErrorText(t *testing.T) {
	base := t.TempDir()
	bundle := config.Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": "bad"}}
	err := sourceDiagnostic(errors.New(filepath.Join(base, "flow.yaml")+":4:3: private-secret"), bundle, base)
	var diag monitor.ConfigDiagnostic
	if !errors.As(err, &diag) || diag.File != "flow.yaml" || diag.Line != 4 || diag.Column != 3 || strings.Contains(err.Error(), "private-secret") {
		t.Fatalf("unsafe or missing diagnostic: %v", err)
	}
}
