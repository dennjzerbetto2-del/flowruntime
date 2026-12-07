# FlowRuntime v0.9.1 — Bugfix propagazione profondità parallel

## Sintomo

Il test `TestParallelRuntimeRejectsDepthBeyondLimit` riceveva `FLOW_PARALLEL_EXECUTION_ERROR` invece di `FLOW_PARALLEL_DEPTH_EXCEEDED` quando il limite veniva superato dentro più gruppi parallel annidati.

## Causa

`parallelBranchFlowError` trasformava ogni errore di branch in un nuovo `FlowError` generico. Il wrapping era utile per gli errori operativi dei branch, ma sovrascriveva il codice stabile di un errore di limite runtime.

## Correzione

Prima di creare il wrapper generico, il runtime attraversa la catena `Unwrap` alla ricerca di `FLOW_PARALLEL_DEPTH_EXCEEDED`. Se presente, restituisce l'errore originale, preservando codice e step che hanno superato il limite. Gli altri errori continuano a essere avvolti in `FLOW_PARALLEL_EXECUTION_ERROR`.

Il test di regressione controlla sia il codice `FLOW_PARALLEL_DEPTH_EXCEEDED` sia lo step `group-0`.

## Compatibilità

Nessuna modifica alla DSL, ai limiti di concorrenza o alle policy `fail-fast` / `continue-on-error`. La modifica riguarda solo la diagnostica/propagazione del superamento del limite di nesting.
