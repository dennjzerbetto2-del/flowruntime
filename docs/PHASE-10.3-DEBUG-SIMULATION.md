# FlowRuntime – Fase 10.3: Debug & Simulation

## Obiettivo

Eseguire un singolo caso di test in modo controllato, usando esclusivamente mock HTTP in-process, e osservare una traccia sintetica del workflow.

## Comando

```bash
flow simulate \
  --config examples/simulation/flow.yaml \
  --suite examples/simulation/flow.test.yaml \
  --test get-product-with-mocked-catalog
```

Output JSON:

```bash
flow simulate \
  --config examples/simulation/flow.yaml \
  --suite examples/simulation/flow.test.yaml \
  --test get-product-with-mocked-catalog \
  --format json
```

`--test` è obbligatorio: viene eseguito un solo caso nominato, non l'intera suite. Il formato `flowruntime.test/v1` è condiviso con `flow test`; le sezioni `mocks` forniscono le risposte downstream e `request` definisce l'input HTTP.

## Traccia

La traccia registra:

- avvio e completamento/fallimento del workflow;
- avvio e completamento/fallimento degli step, con ID e tipo;
- dependency, metodo e status HTTP delle risposte mock;
- durata degli step e delle chiamate mock;
- codice diagnostico stabile in caso di errore.

Gli step paralleli possono intercalarsi nella traccia in base all'ordine effettivo di completamento. I numeri di sequenza descrivono l'ordine osservato nella singola simulazione.

## Garanzie di isolamento e sicurezza

- Ogni dependency configurata viene reindirizzata a un server `httptest` locale, prima della compilazione del programma usato nella simulazione.
- Le URL downstream originali non vengono contattate.
- Una chiamata senza fixture corrispondente fallisce localmente con `FLOW_MOCK_NOT_FOUND` (HTTP 501); non effettua fallback verso il servizio reale.
- Non viene configurato alcun Execution Store; non vengono scritti record o checkpoint.
- Il runtime usa la stessa logica engine per condizioni, trasformazioni, script, retry e parallelismo, ma con trasporto mock locale.
- La traccia non contiene payload request/response, URL, header o credenziali. Gli errori sono ridotti a codici diagnostici; la risposta business non viene stampata.
- La configurazione originale viene validata e compilata prima di creare la copia simulata. Nella copia locale, le configurazioni OAuth2 e TLS/mTLS vengono rimosse: il trasporto è il client locale senza credenziali e non vengono letti certificati/chiavi né contattati token endpoint. I test verificano il comportamento applicativo, non la connettività o l'identità TLS/OAuth2 reali.

## Differenza da `flow test` e `flow dry-run`

- `flow dry-run`: ispezione statica, nessuno step viene eseguito.
- `flow simulate`: esegue un singolo workflow con downstream mock e produce una trace.
- `flow test`: esegue tutti i casi della suite e confronta status/header/body con le aspettative.

## Esempio

Sono inclusi `examples/simulation/flow.yaml` e `examples/simulation/flow.test.yaml`. La dependency usa intenzionalmente un hostname `.invalid`: durante `flow simulate` viene sostituito con il server mock locale.

## Limiti

La simulazione non riproduce DNS, SSRF, TLS/mTLS, OAuth2, autenticazione inbound, rate limiting o latenza reale. Non è un test di integrazione/staging e non va usata per dedurre che il downstream reale sia raggiungibile. I payload delle fixture devono comunque essere dati sintetici e non segreti.

## Perimetro

Nessuna modifica a Docker, immagini, AWS, EKS, Kubernetes o Helm. Nessuna nuova dipendenza Go.
