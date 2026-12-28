package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/configstore"
	"github.com/flowruntime/flowruntime/internal/ir"
)

type fakeEditor struct {
	state          configstore.State
	err            error
	saves, reloads int
}

func (e *fakeEditor) State(context.Context) (configstore.State, error) { return e.state, e.err }
func (e *fakeEditor) Save(_ context.Context, rev int64, b config.Bundle) (configstore.State, error) {
	e.saves++
	if e.err != nil {
		return e.state, e.err
	}
	if e.state.Draft.Revision != rev {
		return e.state, configstore.ErrConflict
	}
	e.state.Draft = configstore.Snapshot{Revision: rev + 1, Bundle: b}
	return e.state, nil
}
func (e *fakeEditor) Reload(_ context.Context, rev int64) (configstore.State, error) {
	e.reloads++
	if e.err != nil {
		return e.state, e.err
	}
	if rev != e.state.Draft.Revision {
		return e.state, configstore.ErrConflict
	}
	e.state.Active = e.state.Draft
	return e.state, nil
}

func TestEditorAuthorizationValidationAndDraftReload(t *testing.T) {
	m, err := New(&ir.Program{}, 5, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	send := func(method, path, body, origin, header string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://monitor.test"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if header != "" {
			r.Header.Set("X-FlowRuntime-Editor", header)
		}
		if auth {
			r.SetBasicAuth("monitor", testPassword)
		}
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		return w
	}
	if w := send("GET", "/api/config", "", "", "", true); w.Code != 404 {
		t.Fatal(w.Code)
	}
	bundle := config.Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": "secret-raw-yaml"}}
	original := configstore.Snapshot{Revision: 1, Bundle: bundle}
	editor := &fakeEditor{state: configstore.State{Active: original, Draft: original}}
	m.SetEditor(editor)
	body := `{"expectedRevision":1,"bundle":{"root":"flow.yaml","files":{"flow.yaml":"edited"}}}`
	for _, tc := range []struct {
		method, path, body, origin, header string
		auth                               bool
		status                             int
	}{
		{"GET", "/api/config", "", "", "", false, 401},
		{"GET", "/api/config", "", "", "", true, 200},
		{"PUT", "/api/config", body, "", "", true, 403},
		{"PUT", "/api/config", body, "http://evil.test", "1", true, 403},
		{"PUT", "/api/config", body + "{}", "http://monitor.test", "1", true, 400},
		{"PUT", "/api/config", `{"expectedRevision":1,"unknown":true}`, "http://monitor.test", "1", true, 400},
		{"POST", "/api/config", body, "http://monitor.test", "1", true, 405},
	} {
		w := send(tc.method, tc.path, tc.body, tc.origin, tc.header, tc.auth)
		if w.Code != tc.status {
			t.Fatalf("%+v => %d %s", tc, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cache header missing")
		}
	}
	if editor.saves != 0 || editor.reloads != 0 {
		t.Fatal("unauthorized mutation")
	}
	w := send("PUT", "/api/config", body, "http://monitor.test", "1", true)
	if w.Code != 200 || editor.state.Draft.Revision != 2 || editor.state.Active.Revision != 1 {
		t.Fatalf("save failed: %d %s", w.Code, w.Body.String())
	}
	if w = send("PUT", "/api/config", body, "", "1", true); w.Code != 409 {
		t.Fatalf("expected conflict %d", w.Code)
	}
	editor.err = errors.Join(ErrInvalidConfig, errors.New("secret compiler output"))
	if w = send("POST", "/api/config/reload", `{"expectedRevision":2}`, "", "1", true); w.Code != 422 || strings.Contains(w.Body.String(), "secret") || editor.state.Active.Revision != 1 {
		t.Fatalf("invalid reload leaked or activated: %d %s", w.Code, w.Body.String())
	}
	editor.err = nil
	if w = send("POST", "/api/config/reload", `{"expectedRevision":2}`, "", "1", true); w.Code != 200 || editor.state.Active.Revision != 2 {
		t.Fatalf("reload failed: %d %s", w.Code, w.Body.String())
	}
	if w = send("GET", "/api/flows", "", "", "", true); strings.Contains(w.Body.String(), "secret-raw-yaml") {
		t.Fatal("raw YAML on structural view")
	}
}

func TestDefinitionUpdatePreservesHistoryConcurrently(t *testing.T) {
	m, err := New(&ir.Program{Service: "old"}, 5, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	finish := m.Start("id", "GET", "/route", time.Now())
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); m.UpdateDefinition(&ir.Program{Service: "new"}, []string{"flows/a.yaml"}) }()
		go func() { defer wg.Done(); _, _ = json.Marshal(m.getDefinition()); _ = m.Snapshot() }()
	}
	wg.Wait()
	finish(200)
	if m.getDefinition().Service != "new" || m.Snapshot().Total != 1 || m.Snapshot().Completed != 1 {
		t.Fatal("update lost monitoring data")
	}
}
