# Fase 6.2 — Diagnostica DSL e analisi statica

## Obiettivo

La v0.7.0 migliora il feedback prima dell'avvio del server e prima dell'esecuzione dei workflow. Gli errori strutturali e i riferimenti a step non validi vengono intercettati durante il caricamento della configurazione; gli errori di sintassi/type-check CEL vengono associati alla posizione del campo `when` durante la compilazione.

## Diagnostica YAML

Il loader costruisce una source map dal documento YAML e associa ogni path di configurazione alla posizione del nodo corrispondente. I diagnostici riportano:

```text
flow.yaml:24:15: FLOW-REF-002 at endpoints[0].steps[2].call.body.customerId: step "customer" is not available yet
```

La posizione è quella della chiave YAML che contiene il valore errato. Se la configurazione viene costruita direttamente in Go, senza passare da `Load`/`LoadFile`, i diagnostici mantengono codice, path e messaggio ma non hanno line/column.

Gli errori di decoding strict (`KnownFields`) includono file, riga e colonna della chiave non riconosciuta quando yaml.v3 fornisce il numero di riga. Gli errori di sintassi YAML per i quali yaml.v3 non espone la colonna usano la colonna 1 come punto di riferimento; non va interpretata come una colonna lessicale esatta.

## Static reference analysis

Sono controllati i riferimenti `${steps...}` presenti in:

- `call.path`, `call.idempotencyKey`, `call.query`, `call.headers`, `call.body`;
- `transform.value`;
- `return.body` e `endpoint.response.body`;
- espressioni CEL nel campo `when`.

Regole di visibilità:

1. Uno step sequenziale può leggere soltanto risultati di step completati prima di esso.
2. Uno step non può leggere se stesso o uno step futuro.
3. Un branch `parallel` vede lo snapshot dei risultati disponibile prima dell'inizio del gruppo. Non può leggere un branch fratello, nemmeno se è dichiarato prima nel YAML.
4. Dopo il completamento del gruppo, gli step successivi possono leggere i risultati dei branch tramite `steps.<branchId>...` oppure `steps.<groupId>.body.<branchId>...`.
5. Uno step `return` è terminale e non produce un risultato consultabile da altri step.

Proprietà di risultato ammesse: `body`, `status`, `headers`, `skipped`. La forma interna di `body` e i nomi degli header restano dinamici e non vengono inferiti staticamente. `status` e `skipped` sono scalari e non possono essere dereferenziati ulteriormente.

Per CEL sono riconosciute le forme `steps.name` e `steps["name"]`, incluse le proprietà successive. La scansione ignora string literal e commenti. Gli indici dinamici, per esempio `steps[request.body.stepId]`, non sono risolti staticamente e restano soggetti alla verifica runtime.

Codici aggiunti:

| Codice | Significato |
|---|---|
| `FLOW-REF-001` | Step o branch parallelo inesistente |
| `FLOW-REF-002` | Riferimento a step futuro, a se stesso o a branch fratello |
| `FLOW-REF-003` | Step terminale che non produce un risultato |
| `FLOW-REF-004` | Riferimento o proprietà di risultato non valida |
| `FLOW-REF-005` | Tentativo di dereferenziare una proprietà scalare |

## CLI

```bash
flow validate --config flow.yaml
```

Il comando carica, valida e compila la configurazione senza aprire il listener HTTP. Gli stessi controlli sono eseguiti da `flow dev`, `flow test`, `flow build` e dall'avvio legacy `flowruntime -config flow.yaml -validate`.

## Limiti intenzionali

- Non viene inferito lo schema JSON dei servizi upstream né quello del body inbound.
- I riferimenti CEL con indice dinamico non sono staticamente risolvibili.
- La scansione CEL identifica i selettori letterali di `steps`; la validazione sintattica e il type-check completi restano affidati a CEL-Go.
- Non cambia l'IR né la semantica di esecuzione dei workflow validi, fatta eccezione per il supporto coerente del campo `skipped` nel resolver `${...}`.
- AWS/IAM/networking e provisioning infrastrutturale restano fuori perimetro e in carico a Ops.
