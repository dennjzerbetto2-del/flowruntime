# FlowRuntime v1.9.0 – Fase 10.3: Debug & Simulation

## Novità

La CLI introduce `flow simulate`, che esegue un singolo caso nominato di una suite `flowruntime.test/v1` usando esclusivamente server mock locali. La stessa engine esegue condizioni, transform, script, retry e parallelismo; le chiamate downstream vengono soddisfatte dalle fixture definite nella suite.

```bash
flow simulate \
  --config examples/simulation/flow.yaml \
  --suite examples/simulation/flow.test.yaml \
  --test get-product-with-mocked-catalog

flow simulate \
  --config examples/simulation/flow.yaml \
  --suite examples/simulation/flow.test.yaml \
  --test get-product-with-mocked-catalog \
  --format json
```

La trace mostra gli eventi workflow/step, dependency, metodo, status delle risposte mock e durate. Non stampa payload, URL, header o credenziali. Se una chiamata non trova una fixture, il mock restituisce HTTP 501; non esiste fallback verso il downstream configurato.

## Isolamento

Tutte le dependency sono riscritte verso server `httptest` in-process prima della compilazione per la simulazione. La copia locale rimuove le configurazioni OAuth2 e TLS/mTLS: non vengono letti certificati/chiavi né contattati token endpoint. Nessun Execution Store viene configurato, quindi non vengono creati execution record o checkpoint. La simulazione copre la logica applicativa e non certifica la connettività o l'identità dei sistemi reali.

## Compatibilità e perimetro

- DSL e formato delle suite `flowruntime.test/v1` invariati.
- `flow test` mantiene il comportamento esistente; `flow dry-run` resta una modalità statica.
- Nessuna nuova dipendenza Go.
- Nessun lavoro Docker, immagini, AWS, EKS, Kubernetes o Helm.

## Stato

Release candidate: eseguire la suite Go completa e i comandi `flow simulate` indicati nella documentazione prima di considerare la release validata.
