# Fase 6.5 — Workflow Reliability & Recovery

**Release target:** v1.0.0  
**Baseline:** v0.9.1

## Obiettivo

Rendere opzionalmente persistenti le esecuzioni FlowRuntime, consentendo di riprendere un workflow dopo un arresto del processo senza rieseguire gli step top-level già completati.

La persistenza è opt-in: senza `ExecutionStore`, `Engine.Execute` mantiene il percorso in memoria e il comportamento precedente.

## Componenti

- `ExecutionStore`: interfaccia per creare, leggere, aggiornare e cercare esecuzioni recuperabili.
- `FileStore`: implementazione JSON con scrittura atomica (`temp file` + `fsync` + `rename`) e permessi directory/file restrittivi.
- `ExecutionRecord`: request, risultati degli step completati, stato, step corrente, fingerprint del workflow, tentativi e scadenza del prossimo retry.
- `Engine.Resume`: ripresa esplicita di un'esecuzione `running`, `interrupted` o `failed`; se l'esecuzione è già `completed`, restituisce la risposta salvata.
- `Engine.Recover`: recupero automatico degli stati `running` e `interrupted` per i workflow registrati.
- `FLOW_EXECUTION_STORE_DIR`: abilita il `FileStore` nell'entrypoint. All'avvio, il server prova a riprendere le esecuzioni rimaste `running` o `interrupted`.

## Semantica dei checkpoint

1. Prima di eseguire uno step top-level viene salvato `CurrentStep`.
2. Dopo il completamento viene salvato il risultato e lo step viene aggiunto a `CompletedSteps`.
3. Al termine viene salvata anche la risposta HTTP finale, così `Resume` su un'esecuzione già completata può restituire lo stesso risultato.
4. In caso di riavvio, gli step top-level in `CompletedSteps` vengono saltati.
5. Un gruppo `parallel` top-level è un singolo checkpoint atomico: se il processo si interrompe prima che il gruppo sia completato, il gruppo viene rieseguito. Gli ID dei branch e i relativi tentativi vengono conservati per stabilizzare le chiamate ripetute.
6. La fingerprint comprende struttura/valori IR, condizioni CEL sorgenti, payload custom JSON, contenuto hash degli script Starlark e configurazione delle dependency. Una modifica incompatibile impedisce il resume (`FLOW_WORKFLOW_VERSION_MISMATCH`).

## Retry persistenti

Prima di ogni tentativo HTTP viene registrato il numero del tentativo. Prima del backoff viene salvato il numero del tentativo successivo e `RetryAt` assoluto. Dopo un riavvio, il runtime attende il tempo residuo prima di riprovare.

In modalità persistente, per i metodi HTTP non idempotenti senza una chiave esplicita viene generata una chiave stabile da `executionID + stepID` e propagata come `Idempotency-Key`. Questo riduce le duplicazioni solo se il downstream applica realmente la deduplicazione. Non equivale a una garanzia exactly-once.

## API Go

```go
store, err := engine.NewFileStore("./data/executions")
if err != nil {
    return err
}

eng, err := engine.NewWithOptions(dependencies, nil, engine.Options{
    Store: store,
})
if err != nil {
    return err
}

// requestID deve essere stabile e univoco per l'esecuzione.
result, err := eng.Execute(ctx, workflow, request, requestID)

// Ripresa manuale di una esecuzione failed/interrupted.
result, err = eng.Resume(ctx, workflow, requestID)

// Recupero all'avvio, usando la registry dei workflow compilati.
results, err := eng.Recover(ctx, map[string]ir.Workflow{
    workflow.Name: workflow,
})
```

`Recover` riprende solo gli stati `running` e `interrupted`. Gli stati `failed` restano disponibili per una decisione esplicita dell'operatore tramite `Resume`.

## Configurazione server

```bash
export FLOW_EXECUTION_STORE_DIR=/var/lib/flowruntime/executions
go run ./cmd/flowruntime --config flow.yaml
```

Il server abilita il `FileStore` e tenta il recovery prima di iniziare ad accettare traffico. Se la variabile non è impostata, non viene creato alcun journal.

## Limiti e garanzie

- `FileStore` è single-process e adatto a sviluppo o singola replica con filesystem persistente. Non offre lock distribuiti né fencing: non va condiviso tra più pod/repliche.
- HA/multi-replica non è supportata in questa release: l'interfaccia è un punto di estensione, ma il protocollo di lease/fencing e la coordinazione tra runtime richiedono una fase successiva. Non condividere lo stesso journal tra processi. Non viene introdotto uno stack database né provisioning AWS.
- Il checkpoint è a livello di step top-level; un gruppo `parallel` viene ripetuto come unità se non ha raggiunto il checkpoint finale.
- Se un servizio downstream ha completato un effetto ma il runtime si arresta prima di salvare il risultato, la chiamata può essere ripetuta. La chiave generata aiuta solo se il downstream la supporta e conserva la deduplicazione per un intervallo sufficiente.
- I record contengono request, header e risultati downstream in JSON. `FileStore` non cifra i dati: directory e volume devono essere protetti e cifrati a livello storage; non usarlo per dati sensibili in produzione senza un adapter cifrato. In particolare, gli header di autenticazione e i body possono contenere segreti o dati personali.
- Non è ancora previsto un TTL/garbage collector dei record. Definire retention e cancellazione nell'adapter di produzione.
- Gli script Starlark devono essere distribuiti immutati durante il recovery; la fingerprint include il loro hash sorgente compilato.
- `Recover` è sincrono e sequenziale all'avvio. I record senza workflow registrato o con fingerprint diversa vengono segnalati e non ripresi.
- La persistenza non annulla gli effetti esterni e non implementa saga/compensazioni.

## Test aggiunti

- Ripresa da un'esecuzione fallita senza rieseguire gli step top-level completati.
- Rifiuto del resume quando cambia la definizione del workflow.
- Recovery automatico di un'esecuzione rimasta `running`.
- Persistenza del numero tentativo e del backoff residuo.
- Chiave idempotenza stabile per una POST ripetuta dopo recovery.
- Elenco dei soli record `running` e `interrupted` per il recovery automatico.
