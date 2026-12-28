# CLI reference

Tutti i comandi possono essere eseguiti dal binario `flow` se installato nel `PATH`, oppure dalla root del repository con `go run ./cmd/flowruntime <comando>`. La seconda forma è utile durante lo sviluppo e non richiede l'installazione globale della CLI.

## Comandi

| Comando | Scopo | Effetti |
|---|---|---|
| `version` | Mostra la versione CLI | Solo output |
| `init` | Genera un progetto da template | Scrive `flow.yaml`, `flow.test.yaml`, `README.md` |
| `validate` | Carica e compila la configurazione | Nessuna chiamata downstream |
| `dry-run` | Mostra il piano statico | Nessuno step, nessuna chiamata downstream, nessun journal |
| `test` | Esegue tutti i contract test | Usa mock HTTP locali |
| `simulate` | Esegue un singolo test con trace | Usa mock locali; non persiste execution |
| `dev` | Avvia il server con configurazione indicata | Può chiamare downstream reali |
| `build` | Valida YAML e compila il binario | Scrive il binario indicato; non incorpora YAML/script |
| `executions list` | Elenca execution persistite | Read-only |
| `executions show` | Mostra dettaglio di una execution | Read-only |

## `flow version`

```bash
flow version
```

Non accetta flag o argomenti.

## `flow init`

```bash
flow init --list-templates
flow init --template rest-proxy --name catalog-api --dir ./catalog-api
flow init --template multi-service --name order-aggregator --dir ./order-aggregator
flow init --template retry --name payment-api --dir ./payment-api --force
```

| Flag | Default | Descrizione |
|---|---|---|
| `--template` | `rest-proxy` | `rest-proxy`, `multi-service` o `retry` |
| `--name` | `<template>-service` | Nome servizio: 1–63 caratteri, inizia con lettera; lettere, cifre, `-`, `_` |
| `--dir` | `.` | Directory di destinazione |
| `--force` | `false` | Consente di sostituire i file generati regolari già esistenti |
| `--list-templates` | `false` | Elenca i template e termina; non si combina con le opzioni di generazione |

I template sono incorporati nella CLI. Non esiste in questa versione un registry/plugin API per aggiungere template esterni: per un flusso personalizzato genera il template più vicino e modifica i file YAML, fixture e README. Conserva la suite di contract test come specifica eseguibile del comportamento atteso.

## `flow validate`

```bash
flow validate --config flow.yaml
flow validate --config flow.yaml --format json
```

| Flag | Default | Descrizione |
|---|---|---|
| `--config` | `flow.yaml` | File YAML da caricare |
| `--format` | `text` | `text` oppure `json` |

Valida schema, riferimenti, espressioni, script e compilazione del workflow. Non invia richieste HTTP ai downstream.

## `flow dry-run`

```bash
flow dry-run --config flow.yaml
flow dry-run --config flow.yaml --format json
flow dry-run --config flow.yaml --method POST --path /orders
```

| Flag | Default | Descrizione |
|---|---|---|
| `--config` | `flow.yaml` | File YAML |
| `--format` | `text` | `text` oppure `json` |
| `--method` | vuoto | Metodo endpoint da selezionare |
| `--path` | vuoto | Path endpoint da selezionare |

`--method` e `--path` devono essere specificati insieme. Il piano descrive step, dipendenze, retry e gruppi parallel senza eseguire il workflow. I dettagli sensibili come URL downstream, nomi delle variabili credenziali e percorsi TLS non vengono inclusi.

## `flow test`

```bash
flow test --config flow.yaml --suite flow.test.yaml
```

| Flag | Default | Descrizione |
|---|---|---|
| `--config` | `flow.yaml` | Configurazione del servizio |
| `--suite` | `flow.test.yaml` | Suite `flowruntime.test/v1` |

Esegue tutti i casi della suite con mock locali in-process. Le dependency vengono reindirizzate ai mock: il comando verifica il contratto e il workflow, non connettività, certificati o identità dell'ambiente reale.

## `flow simulate`

```bash
flow simulate --config flow.yaml --suite flow.test.yaml --test get-product
flow simulate --config flow.yaml --suite flow.test.yaml --test get-product --format json
```

| Flag | Default | Descrizione |
|---|---|---|
| `--config` | `flow.yaml` | Configurazione del servizio |
| `--suite` | `flow.test.yaml` | Suite di mock e richieste |
| `--test` | obbligatorio | Nome esatto di un singolo test |
| `--format` | `text` | `text` oppure `json` |

La trace è diagnostica e sanitizzata. Non include payload, URL, header o credenziali. Non usa l'Execution Store e non simula la negoziazione TLS/mTLS o OAuth2 reale.

## `flow dev`

```bash
flow dev --config flow.yaml
flow dev --config flow.yaml --monitor-address 127.0.0.1:8081
```

| Flag | Default | Descrizione |
|---|---|---|
| `--config` | `flow.yaml` | File YAML principale |
| `--monitor-address` | `FLOW_MONITOR_ADDRESS` o vuoto | Listener separato della console di monitoraggio, disabilitato se vuoto |

Avvia il server HTTP. Le chiamate ai downstream sono reali: prima di eseguire, configura URL e policy di rete corretti. Il listener predefinito è `:8080` se `server.address` è omesso.

La console è opzionale e disponibile solo su un indirizzo IP di loopback (es. `127.0.0.1:8081` o `[::1]:8081`). Imposta `FLOW_MONITOR_PASSWORD` nell'ambiente prima di abilitarla. Il nome utente Basic è `monitor`. Imposta anche `FLOW_CONFIG_STORE_SQLITE` oppure `FLOW_CONFIG_STORE_DSN` per rendere il catalogo DB la sorgente attiva e abilitare l’editor con reload controllato. Consulta [Console di monitoraggio](MONITORING-CONSOLE.md) per sicurezza, dati e limiti.

## `flow build`

```bash
flow build --config flow.yaml --out ./bin/flow
```

| Flag | Default | Descrizione |
|---|---|---|
| `--config` | `flow.yaml` | Configurazione da validare prima della build |
| `--out` | `flow` | Percorso del binario |

Il binario non incorpora il file YAML, gli script Starlark, i certificati o i segreti. Fornisci questi artefatti separatamente al runtime. Il comando non costruisce immagini container.

## `flow executions list`

Richiede uno store persistente configurato tramite una delle variabili `FLOW_EXECUTION_STORE_DIR` o `FLOW_EXECUTION_STORE_DSN`.

```bash
flow executions list
flow executions list --status failed --limit 20
flow executions list --workflow order-workflow --offset 20 --format json
```

| Flag | Default | Descrizione |
|---|---|---|
| `--status` | vuoto | `running`, `interrupted`, `failed`, `completed` |
| `--workflow` | vuoto | Filtro per nome workflow |
| `--limit` | `50` | Record da restituire, da 1 a 500 |
| `--offset` | `0` | Record da saltare |
| `--format` | `text` | `text` oppure `json` |

## `flow executions show`

```bash
flow executions show --id <execution-id>
flow executions show --id <execution-id> --format json
```

| Flag | Default | Descrizione |
|---|---|---|
| `--id` | obbligatorio | ID execution persistita |
| `--format` | `text` | `text` oppure `json` |

Inspector è read-only: non esegue workflow, non modifica checkpoint e non acquisisce lease. Mostra stato, step, tentativi e codici errore stabili, non payload o credenziali.

## Compatibilità CLI legacy

Resta disponibile l'avvio diretto:

```bash
flowruntime -config flow.yaml
flowruntime -config flow.yaml -validate
```

La forma moderna `flow dev` e `flow validate` è preferibile per script e documentazione.
