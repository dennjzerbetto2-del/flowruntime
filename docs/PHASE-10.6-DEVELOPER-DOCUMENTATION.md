# Fase 10.6 — Developer Documentation

**Release:** FlowRuntime v1.12.0 (documentation candidate)  
**Baseline:** v1.11.0 validata  
**Tipo di modifica:** documentazione e onboarding; nessuna modifica al runtime o alla DSL.

## Obiettivo

Rendere possibile a un nuovo sviluppatore comprendere il modello FlowRuntime, generare un progetto, scrivere una configurazione, verificarla con test locali e avviare un servizio senza dover ricostruire il comportamento dal codice.

## Artefatti

- `docs/GETTING-STARTED.md`: tutorial end-to-end, dal progetto scaffold all'avvio locale.
- `docs/CLI-REFERENCE.md`: riferimento dei comandi, flag, effetti e modalità di esecuzione.
- `docs/DSL-REFERENCE.md`: riferimento operativo per documento YAML, dependency, step, riferimenti e contract test.
- `docs/SECURITY-GUIDE.md`: sicurezza inbound/outbound, OAuth2 opzionale, TLS/mTLS, SSRF, Starlark, logging e persistenza.
- README aggiornato come landing page con collegamenti e quick start coerente.

## Decisioni e limiti esplicitati

- I template `rest-proxy`, `multi-service` e `retry` sono incorporati nella CLI. Non è presente un'interfaccia di plugin per template esterni; i progetti generati sono personalizzabili modificando YAML, fixture e README.
- `flow test` usa mock locali per l'intera suite; `flow simulate` seleziona un solo caso e produce una trace. Nessuno dei due sostituisce i test di rete/TLS/OAuth2 in staging.
- `flow build` valida la configurazione e compila il binario, ma non incorpora YAML/script e non produce immagini container.
- OAuth2 outbound è opzionale per dependency; l'assenza di `auth` non aggiunge OAuth2. TLS/mTLS e policy di rete sono separati.
- La Fase 7.3 di token/credential lifecycle avanzato resta fuori scope, in accordo con la decisione progettuale.
- Nessun Docker, registry, Kubernetes, EKS, AWS, CloudFormation o Helm: restano fuori perimetro applicativo e in carico a Ops.

## Verifiche documentali

- Verificare che gli esempi YAML e CLI siano coerenti con `cmd/flowruntime`, `internal/config` e i template v1.11.0.
- Eseguire i comandi di quick start in ambiente Go con dipendenze disponibili.
- Eseguire `go test ./...`, `go test -race ./...`, `go vet ./...` e `go build ./...` per confermare che il cambiamento documentale non abbia introdotto regressioni.

La release resta candidate fino alla conferma dei controlli nell'ambiente di sviluppo dell'utente.
