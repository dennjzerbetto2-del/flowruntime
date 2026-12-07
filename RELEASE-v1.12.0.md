# FlowRuntime v1.12.0 — Fase 10.6: Developer Documentation

**Stato:** candidate, in attesa della validazione utente.  
**Baseline:** v1.11.0 validata.  
**CLI:** `FlowRuntime 1.12.0`.

## Obiettivo

Completare la Developer Experience con documentazione pratica e riferimenti coerenti con il comportamento effettivamente implementato.

## Contenuto

- Tutorial end-to-end per creare, validare, testare, simulare, avviare e compilare un progetto.
- Riferimento CLI per tutti i comandi e flag supportati.
- Riferimento DSL `flowruntime/v0.1` per configurazioni, dependency, step, riferimenti e suite di test.
- Guida di sicurezza per OIDC inbound, SSRF/DNS, OAuth2 outbound opzionale, TLS/mTLS, Starlark, redaction e persistenza.
- README riorganizzato come punto d'ingresso alla documentazione.

## Compatibilità

- Nessuna modifica al comportamento del runtime, alla DSL, all'HTTP API, al journal o allo schema PostgreSQL.
- Aggiornata la versione dichiarata dalla CLI a `1.12.0`; comandi e flag restano invariati. Nessuna nuova dipendenza Go.
- Nessun Docker, immagine, registry, Kubernetes, EKS, AWS, CloudFormation o Helm.
- La Fase 7.3 Token & Credential Lifecycle resta esclusa.
- I template restano incorporati nella CLI; non viene introdotto un sistema di plugin template.

## Validazione richiesta

```bash
go mod tidy
gofmt -w ./cmd ./internal

go test ./...
go test -race ./...
go vet ./...
go build ./...

go run ./cmd/flowruntime version

go run ./cmd/flowruntime init --list-templates
```

Eseguire inoltre i comandi Quick Start descritti in `docs/GETTING-STARTED.md` in un ambiente locale con le dipendenze Go disponibili. I comandi che avviano il server o effettuano chiamate downstream devono essere eseguiti solo dopo aver configurato endpoint autorizzati.

## Stato

Candidate: i controlli devono essere confermati dall'utente. Nessun esito PASS è dichiarato in questa release prima dell'esecuzione.
