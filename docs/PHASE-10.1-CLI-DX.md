# FlowRuntime – Fase 10.1: CLI Developer Experience

## Obiettivo

Migliorare l'integrazione della CLI nei flussi locali, negli editor e nelle pipeline CI senza introdurre dipendenze runtime o modificare il formato DSL.

## Funzionalità

### `flow version`

Stampa la versione della CLI:

```bash
flow version
# FlowRuntime 1.7.0
```

Il comando non accetta argomenti aggiuntivi.

### `flow validate --format`

Il formato predefinito resta `text` e mantiene il comportamento precedente:

```bash
flow validate --config flow.yaml
```

Per strumenti automatici è disponibile `json`:

```bash
flow validate --config flow.yaml --format json
```

Schema dell'output:

```json
{
  "valid": true,
  "service": "orders",
  "version": "2.1.0",
  "endpoints": 1,
  "dependencies": 1,
  "routes": [
    { "method": "POST", "path": "/orders", "workflow": "create-order", "steps": 3 }
  ]
}
```

Le route sono ordinate per path e poi per method per rendere stabile il risultato. Il riepilogo non include URL downstream, impostazioni TLS/OAuth2, nomi delle variabili d'ambiente o valori di credenziali.

Un formato diverso da `text` o `json` produce un errore. Gli errori di caricamento e compilazione continuano a essere restituiti sul canale stderr dal processo CLI; l'output JSON è emesso solo in caso di validazione riuscita.

## Compatibilità

- Nessuna modifica a DSL, IR, HTTP API o execution engine.
- Nessuna nuova dipendenza Go.
- `flow validate` senza `--format` conserva l'output testuale esistente.
- Nessun requisito Docker, Kubernetes, EKS o Helm.

## Test

```bash
gofmt -w ./cmd ./internal
go test ./cmd/flowruntime -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
```
