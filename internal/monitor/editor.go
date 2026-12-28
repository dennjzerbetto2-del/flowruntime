package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/configstore"
	"github.com/flowruntime/flowruntime/internal/ir"
)

const maxEditorRequestBytes = 25 << 20

// ErrInvalidConfig identifies invalid, unactivatable or unsupported configurations.
// The response deliberately omits underlying diagnostics which may contain secrets.
var (
	ErrInvalidConfig        = errors.New("invalid or unsupported configuration")
	ErrReloadExecutionStore = errors.New("reload unavailable with execution store")
	ErrReloadDeployment     = errors.New("reload changes startup settings")
)

// ConfigDiagnostic contains only a known bundle filename and source position,
// never the raw parser/compiler error or expanded environment variables.
type ConfigDiagnostic struct {
	File   string
	Line   int
	Column int
}

func (d ConfigDiagnostic) Error() string { return "invalid configuration at source position" }
func (d ConfigDiagnostic) Unwrap() error { return ErrInvalidConfig }

// ConfigEditor operates on persisted drafts and the active revision.
type ConfigEditor interface {
	State(ctx context.Context) (configstore.State, error)
	Save(ctx context.Context, expectedRevision int64, bundle config.Bundle) (configstore.State, error)
	Reload(ctx context.Context, expectedRevision int64) (configstore.State, error)
}

// SetEditor enables YAML editing; call before starting the monitor listener.
func (m *Monitor) SetEditor(editor ConfigEditor) {
	m.editor = editor
}

// UpdateDefinition atomically replaces the visible compiled structure, without
// touching request history. The caller invokes this after successful activation.
func (m *Monitor) UpdateDefinition(program *ir.Program, files []string) {
	if program == nil {
		return
	}
	definition := describe(program)
	definition.SourceFiles = safeSources(files)
	m.definitionMu.Lock()
	m.definition = definition
	m.definitionMu.Unlock()
}

func (m *Monitor) getDefinition() Definition {
	m.definitionMu.RLock()
	defer m.definitionMu.RUnlock()
	return m.definition
}

type editorMutation struct {
	ExpectedRevision int64         `json:"expectedRevision"`
	Bundle           config.Bundle `json:"bundle"`
}

func editorError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// Browser mutations require a non-simple custom header and a same-origin
// Origin, when supplied. No forwarded host/protocol headers are trusted.
func editorMutationAllowed(r *http.Request) bool {
	if r.Header.Get("X-FlowRuntime-Editor") != "1" {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	if site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if origin != scheme+"://"+r.Host {
			return false
		}
	}
	return true
}

func decodeEditor(w http.ResponseWriter, r *http.Request, dest any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		editorError(w, http.StatusUnsupportedMediaType, "Content-Type application/json richiesto")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxEditorRequestBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err = dec.Decode(dest)
	if err == nil {
		if trailing := dec.Decode(new(any)); trailing != io.EOF {
			if trailing != nil {
				err = trailing
			} else {
				err = errors.New("trailing data")
			}
		}
	}
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			editorError(w, http.StatusRequestEntityTooLarge, "Configurazione troppo grande")
		} else {
			editorError(w, http.StatusBadRequest, "Richiesta JSON non valida")
		}
		return false
	}
	return true
}

func (m *Monitor) serveEditor(w http.ResponseWriter, r *http.Request) {
	if m.editor == nil {
		http.NotFound(w, r)
		return
	}
	var state configstore.State
	var err error
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/config":
		state, err = m.editor.State(r.Context())
	case (r.Method == http.MethodPut && r.URL.Path == "/api/config") ||
		(r.Method == http.MethodPost && r.URL.Path == "/api/config/reload"):
		if !editorMutationAllowed(r) {
			editorError(w, http.StatusForbidden, "Origine o intestazione della richiesta non valida")
			return
		}
		if r.Method == http.MethodPut {
			var input editorMutation
			if !decodeEditor(w, r, &input) {
				return
			}
			if input.ExpectedRevision < 1 {
				editorError(w, http.StatusBadRequest, "Revisione non valida")
				return
			}
			if err := config.ValidateBundle(input.Bundle); err != nil {
				editorError(w, http.StatusUnprocessableEntity, "Struttura o dimensioni del bundle non valide")
				return
			}
			state, err = m.editor.Save(r.Context(), input.ExpectedRevision, input.Bundle)
		} else {
			var input struct {
				ExpectedRevision int64 `json:"expectedRevision"`
			}
			if !decodeEditor(w, r, &input) {
				return
			}
			if input.ExpectedRevision < 1 {
				editorError(w, http.StatusBadRequest, "Revisione non valida")
				return
			}
			state, err = m.editor.Reload(r.Context(), input.ExpectedRevision)
		}
	default:
		allow := "POST"
		if strings.HasSuffix(r.URL.Path, "/config") {
			allow = "GET, PUT"
		}
		w.Header().Set("Allow", allow)
		editorError(w, http.StatusMethodNotAllowed, "Metodo non consentito")
		return
	}
	var diagnostic ConfigDiagnostic
	switch {
	case err == nil:
		writeJSON(w, state)
	case errors.Is(err, configstore.ErrConflict):
		editorError(w, http.StatusConflict, "Revisione modificata: aggiorna la bozza prima di riprovare")
	case errors.Is(err, ErrReloadExecutionStore):
		editorError(w, http.StatusUnprocessableEntity, "Reload non disponibile con la persistenza delle execution attiva: la recovery usa la configurazione di avvio.")
	case errors.Is(err, ErrReloadDeployment):
		editorError(w, http.StatusUnprocessableEntity, "Il reload può modificare solo gli endpoint e i workflow; service, server, runtime e dependencies devono restare invariati.")
	case errors.As(err, &diagnostic):
		editorError(w, http.StatusUnprocessableEntity, fmt.Sprintf("Configurazione non valida: %s, riga %d, colonna %d. Verifica sintassi, riferimenti e vincoli DSL.", diagnostic.File, diagnostic.Line, diagnostic.Column))
	case errors.Is(err, ErrInvalidConfig):
		editorError(w, http.StatusUnprocessableEntity, "Configurazione non valida o non attivabile; verifica la sintassi, i riferimenti e i vincoli del runtime")
	default:
		editorError(w, http.StatusInternalServerError, "Operazione non riuscita; riprova dopo aver verificato lo stato")
	}
}
