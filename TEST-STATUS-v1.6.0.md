# Test status — FlowRuntime v1.6.0 candidate

## Eseguito in questo ambiente

- `gofmt` sui file Go modificati — completato.
- `go test ./internal/auth ./internal/security -count=1` — PASS.
- `go test ./internal/httpclient ./internal/observability ...` — NON COMPLETATO: alcune dipendenze Go non sono nella cache e `proxy.golang.org` non è raggiungibile (errore DNS/rete).

## Da eseguire nell'ambiente di sviluppo

```bash
go mod tidy
gofmt -w ./cmd ./internal

go test ./internal/auth ./internal/httpclient ./internal/httpserver ./internal/observability ./internal/security -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
go run ./cmd/flowruntime validate --config examples/nested-parallel/flow.yaml
```

La candidate diventa release validata solo dopo esito positivo dei comandi sopra e verifica dell'output CLI. Dopo i test, eseguire inoltre i test di staging con l'identity provider aziendale e i certificati/reti effettivi.
