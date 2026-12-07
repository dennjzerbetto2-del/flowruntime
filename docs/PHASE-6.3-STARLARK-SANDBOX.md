# Fase 6.3 — Starlark sandboxed

## Obiettivo

Aggiungere trasformazioni programmabili senza trasformare FlowRuntime in un runtime general purpose. CEL resta dedicato alle condizioni `when`; Starlark viene usato esclusivamente nello step `script`.

## Contratto DSL

```yaml
- id: normalized
  script:
    file: scripts/normalize_order.star
    input:
      order: "${steps.order.body}"
```

Ogni file deve definire:

```python
def run(input):
    return {"normalized": True}
```

L'input viene risolto dal resolver FlowRuntime prima dell'invocazione. Il valore restituito diventa `steps.<id>.body` e può essere usato da `transform`, `call` e `response` successivi.

## Compilazione e ciclo di vita

1. `config.LoadFile` conserva il percorso del file YAML.
2. Il compiler risolve `script.file` rispetto alla directory del file di configurazione.
3. Vengono rifiutati path assoluti, path traversal e symlink che puntano fuori dalla directory.
4. Il sorgente viene letto con limite 256 KiB, parsato e compilato in startup.
5. La compilazione verifica che il programma definisca `run(input)` e che non contenga `load`.
6. L'IR conserva il programma compilato dietro un'interfaccia generica, senza importare tipi Starlark nel modello IR.
7. Ogni esecuzione crea un nuovo Starlark thread e un nuovo ambiente globale; il programma compilato immutabile può essere condiviso fra richieste concorrenti.

## Capability e limiti

- Nessun builtin host personalizzato.
- Nessun modulo `load`; nessun filesystem, rete, environment o clock esposti.
- `print` è silenziato.
- Input ricorsivamente immutabile.
- Output limitato a valori JSON; chiavi dei dizionari stringa; rifiutati bytes, set, funzioni, cicli e interi fuori da int64.
- Sorgente: 256 KiB.
- Input JSON: 1 MiB.
- Output JSON: 1 MiB.
- Profondità massima di conversione: 64.
- Budget: 1.000.000 di istruzioni Starlark per invocazione.
- La cancellazione del context Go chiama `Thread.Cancel`.
- Gli step script non sono supportati nei branch `parallel`.

## Confine di sicurezza e memoria

Starlark limita le capability e fornisce un budget deterministico di istruzioni, ma il progetto Starlark-Go non espone un limite di heap per singolo thread. I limiti input/output riducono la superficie di consumo, ma non equivalgono a un hard memory cap: una singola operazione Starlark può allocare molta memoria prima della serializzazione dell'output.

Di conseguenza, in v0.8 gli script devono essere codice controllato e revisionato insieme al servizio. Non usare questo sandbox in-process per eseguire codice caricato da tenant o utenti non fidati. Per tale scenario introdurre un worker separato con limiti OS/cgroup, deadline wall-clock e terminazione del processo.

## Errori runtime

- `FLOW_SCRIPT_INPUT_ERROR`: risoluzione del valore `input` fallita.
- `FLOW_SCRIPT_ERROR`: esecuzione Starlark fallita, budget superato o output non serializzabile.

## Verifica

```bash
go mod tidy
go test ./internal/starlarkx ./internal/config ./internal/compiler ./internal/engine -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
go run ./cmd/flowruntime validate --config examples/starlark-transform/flow.yaml
```

La CLI `validate` compila gli script senza eseguire il workflow o contattare dipendenze downstream.
