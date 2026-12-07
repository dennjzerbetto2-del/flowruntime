# Test status — FlowRuntime v1.8.0 (candidate)

## Baseline

La release parte dal pacchetto v1.7.1, validato dall'utente.

## Modifiche da verificare

- Nuovo comando `flow dry-run` in formato testuale e JSON.
- Filtro endpoint `--method` + `--path`.
- Piano ricorsivo per step parallel annidati.
- Redazione dei dettagli sensibili delle dependency nell'output.
- Test unitari per piano, ordinamento, nested parallel, filtro endpoint e redazione.

## Stato esecuzione test

`gofmt -w ./cmd ./internal` è stato eseguito. L'esecuzione dei test Go in questo ambiente non è stata completata: il Go module proxy (`proxy.golang.org`) non è raggiungibile e alcune dipendenze non sono presenti nella cache locale. Non dichiarare la release validata finché l'intera suite non è stata eseguita nell'ambiente di sviluppo dell'utente.

## Comandi richiesti

```bash
go mod tidy
gofmt -w ./cmd ./internal
go test ./cmd/flowruntime -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
go run ./cmd/flowruntime version
go run ./cmd/flowruntime dry-run --config examples/nested-parallel/flow.yaml
go run ./cmd/flowruntime dry-run --config examples/nested-parallel/flow.yaml --format json
```
