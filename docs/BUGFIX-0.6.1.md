# FlowRuntime v0.6.1 — bugfix contract test HTTP 400

## Sintomo

`TestRunContractSuiteWithDependencyMock` si aspettava HTTP 200 ma riceveva HTTP 400. Il problema compariva anche con `go test -race`.

## Causa

La configurazione DSL dichiara `CallSpec.IdempotencyKey` come `string`, mentre il modello IR usa `any` per conservare l'espressione da valutare a runtime. Il compilatore assegnava direttamente la stringa vuota (valore zero quando la proprietà era omessa) all'interfaccia.

In Go un'interfaccia che contiene una stringa vuota non è nil: `call.IdempotencyKey != nil` risultava quindi vero. L'executor tentava di validare la chiave vuota e restituiva `FLOW_IDEMPOTENCY_KEY_INVALID`, mappato a HTTP 400.

## Correzione

Il compilatore ora inizializza `idempotencyKey` a `nil` e assegna l'espressione soltanto se la stringa DSL non è vuota. Le chiavi dinamiche come `${request.header.Idempotency-Key}` restano invariate.

Aggiunto un test nel package `compiler` che verifica che il campo IR resti nil quando la proprietà è omessa. Il contract runner include il body HTTP nei messaggi di mismatch di status per semplificare diagnosi future.

## Verifica

Eseguire nella checkout del progetto:

```bash
gofmt -w ./cmd ./internal
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

La generazione di questo pacchetto è stata verificata con `gofmt`. I test Go completi non sono stati eseguiti in questo ambiente perché i moduli Go non erano disponibili nella cache e l'accesso a `proxy.golang.org` non era raggiungibile. La conferma finale va quindi eseguita nell'ambiente dell'utente, dove `go mod tidy` ha già scaricato le dipendenze.
