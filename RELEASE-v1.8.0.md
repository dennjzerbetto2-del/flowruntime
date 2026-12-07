# FlowRuntime v1.8.0 – Fase 10.2: Static Dry-run

## Novità

La CLI introduce `flow dry-run`, che carica e compila la configurazione e mostra un piano statico degli endpoint e degli step, inclusi gruppi parallel annidati e dettagli non sensibili delle dependency.

```bash
flow dry-run --config examples/nested-parallel/flow.yaml
flow dry-run --config examples/nested-parallel/flow.yaml --format json
flow dry-run --config flow.yaml --method POST --path /orders
```

La modalità non esegue workflow, CEL, trasformazioni o script; non invia HTTP, non inizializza autenticazione outbound e non scrive su FileStore/Postgres. Gli URL downstream, i nomi delle variabili credenziali e i path TLS non vengono esposti.

La simulazione con risposte stub non è inclusa in questa release; per testare chiamate e risposte simulate resta disponibile `flow test` con suite contrattuali.

## Compatibilità

Nessuna modifica a DSL, API, engine o persistence. Nessun lavoro Docker/EKS/Helm. Nessuna nuova dipendenza.

## Stato

Release candidate: i test devono essere eseguiti nell'ambiente Go dell'utente prima della validazione.
