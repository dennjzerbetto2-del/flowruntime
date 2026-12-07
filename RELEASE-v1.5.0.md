# FlowRuntime v1.5.0 — Fase 7.4 Secure Logging & Error Redaction

## Stato

**Candidate da validare nell'ambiente di sviluppo.** La baseline è FlowRuntime v1.4.0. `gofmt` è stato eseguito. Il test `go test ./internal/security -count=1` è passato. I test che compilano i package con dipendenze esterne non sono stati completati in questo ambiente: il download da `proxy.golang.org` fallisce per indisponibilità DNS/rete. Non considerare la release validata finché la suite completa non termina con successo.

## Contenuto

- Redazione di Bearer token, password, client secret, refresh/access/id token, API key e query string URL sensibili.
- Handler JSON `slog` che redige attributi strutturati e sopprime oggetti `Any` arbitrari.
- Cause di `FlowError` escluse dalla stringa pubblica, mantenendo `Unwrap()`.
- Redazione dei messaggi di errore HTTP e dei risultati errore dei branch parallel.
- Journal di esecuzione che salvano il codice errore stabile, non il testo grezzo della causa.

## Compatibilità e limiti

- DSL e configurazione v1.4.0 invariate.
- OAuth2 outbound resta opzionale; dependency senza `auth` restano anonime.
- Payload di successo non alterati; i segreti non devono essere inseriti nei payload DSL.
- I journal preesistenti non sono bonificati retroattivamente.
- Nessuna modifica AWS/IAM/VPC/EKS: infrastruttura gestita da Ops.

## Documentazione

- `docs/PHASE-7.4-SECURE-LOGGING-ERROR-REDACTION.md`
- `README.md`
- `CHANGELOG.md`
