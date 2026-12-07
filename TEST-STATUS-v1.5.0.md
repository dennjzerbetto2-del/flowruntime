# Test status — FlowRuntime v1.5.0 candidate

## Eseguito in questo ambiente

- `gofmt -w ./cmd ./internal` — completato.
- `go test ./internal/security -count=1` — PASS.
- `go test ./internal/observability ./internal/engine ./internal/httpserver` — NON COMPLETATO: dipendenze Go non disponibili nella cache e `proxy.golang.org` irraggiungibile per errore DNS/rete.

## Da eseguire nell'ambiente di sviluppo

```bash
go mod tidy
gofmt -w ./cmd ./internal

go test ./internal/security ./internal/observability ./internal/engine ./internal/httpserver -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
go run ./cmd/flowruntime validate --config examples/nested-parallel/flow.yaml
```

La candidate diventa release validata solo dopo esito positivo dei comandi sopra e verifica dell'output CLI.
