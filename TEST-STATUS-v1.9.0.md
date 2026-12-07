# Test status — FlowRuntime v1.9.0 (validata)

## Baseline

La release parte da v1.8.0, validata dall'utente.

## Modifiche da verificare

- Nuovo comando `flow simulate` con selezione obbligatoria di un singolo test nominato.
- Reindirizzamento di tutte le dependency a server mock in-process prima della compilazione.
- Traccia workflow/step e risultati upstream mock, con durata e codici diagnostici sanitizzati.
- Output testuale e JSON senza payload, URL, header o credenziali.
- Test per simulazione con chiamata + trasformazione, fixture mock, trace e selezione test.
- Esempio eseguibile in `examples/simulation/`.

## Stato esecuzione test — PASS confermato dall'utente

L'utente ha eseguito con esito positivo `go mod tidy`, `gofmt`, test mirati `contracttest`/CLI, `go test ./...`, `go test -race ./...`, `go vet ./...`, `go build ./...`, `flow version` (1.9.0) e la simulazione selezionata in formato testuale e JSON. La trace ha mostrato HTTP 200 e completamento del workflow; l'output ha confermato l'uso esclusivo di mock locali e l'assenza di chiamate downstream reali. Fase 10.3 e v1.9.0 sono validate.

## Comandi richiesti

```bash
go mod tidy
gofmt -w ./cmd ./internal
go test ./internal/contracttest ./cmd/flowruntime -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
go run ./cmd/flowruntime version
go run ./cmd/flowruntime simulate \
  --config examples/simulation/flow.yaml \
  --suite examples/simulation/flow.test.yaml \
  --test get-product-with-mocked-catalog
go run ./cmd/flowruntime simulate \
  --config examples/simulation/flow.yaml \
  --suite examples/simulation/flow.test.yaml \
  --test get-product-with-mocked-catalog \
  --format json
```
