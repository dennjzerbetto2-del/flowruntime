# FlowRuntime v1.7.1 – Phase 10.1

## Developer Experience: CLI

Questa release introduce due miglioramenti alla CLI:

- `flow version` per identificare rapidamente la versione installata.
- `flow validate --format json` per integrare la validazione in CI, editor e tool esterni.

L'output JSON è deterministico e non espone dettagli di connessione o configurazioni sensibili delle dependency. Il formato testuale resta quello predefinito e compatibile con gli script esistenti.

## Perimetro

La release parte dalla baseline validata v1.6.0. Non modifica DSL, IR, engine, API HTTP, persistenza o configurazione infrastrutturale. Docker, immagini container, EKS e Helm restano fuori dal perimetro applicativo FlowRuntime gestito in questa fase.

## Validazione

La suite completa deve essere eseguita nell'ambiente Go dell'utente. Nel nostro ambiente la risoluzione di dipendenze Go è stata impedita dall'indisponibilità di `proxy.golang.org`; pertanto questa è una release candidate in attesa di validazione.


## Correzione v1.7.1

- Allineato `TestVersion` alla costante `cliVersion`, eliminando l'aspettativa obsoleta `1.6.0`.
- Aggiornata la versione CLI a `1.7.1` in `VERSION` e nel codice.
- Il campo `version` del JSON di validazione rappresenta la versione DSL del workflow (ad esempio `0.9.0`), non la versione del binario CLI.
- La correzione non modifica il comportamento del runtime né lo schema JSON.
