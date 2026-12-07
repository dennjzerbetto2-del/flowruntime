# Fase 7.4 — Secure Logging & Error Redaction

## Obiettivo

Ridurre l'esposizione accidentale di credenziali nei log applicativi, negli errori HTTP e nei journal delle esecuzioni, senza cambiare la DSL o il contratto funzionale dei workflow.

## Modifiche

- Aggiunto `internal/security` con riconoscimento dei nomi di campo sensibili e redazione conservativa di Bearer token, assegnazioni comuni di secret/password/API key e query string URL con parametri sensibili.
- Il logger JSON usa un handler `slog` che redige gli attributi con chiavi sensibili, le stringhe e i messaggi; gli oggetti `Any` non-error vengono omessi per evitare serializzazione accidentale di strutture con segreti annidati. Gli errori `Any` vengono convertiti in testo redatto.
- `FlowError.Error()` non concatena più la causa sottostante. `Unwrap()` resta disponibile per classificazione e mapping interni.
- Le risposte HTTP di errore applicano la redazione al messaggio prima della serializzazione.
- I journal persistenti salvano il codice errore stabile, non la stringa dell'errore sottostante.
- I messaggi di errore dei branch parallel vengono redatti prima di essere inclusi nei risultati parziali.

## Compatibilità e limiti

- Configurazione, DSL, codici errore, status HTTP e comportamento OAuth2 opzionale restano invariati.
- Nessun token viene aggiunto o inoltrato da questa fase.
- La redazione è una difesa aggiuntiva, non sostituisce il divieto di inserire credenziali nei messaggi applicativi né la protezione di log, journal e telemetria a livello infrastrutturale.
- I payload di business e le risposte di successo non vengono riscritti: potrebbero contenere dati applicativi che fanno parte del contratto. Evitare di inserire segreti nei payload, nelle espressioni o nei risultati dei workflow.
- I campi `Any` arbitrari passati al logger sono intenzionalmente soppressi; preferire attributi strutturati scalari.
- I record già persistiti prima dell'aggiornamento non vengono retroattivamente bonificati.

## Test

Aggiunti test per riconoscimento/redazione dei segreti, esclusione delle cause da `FlowError.Error()`, persistenza del solo codice errore e redazione del messaggio HTTP. Eseguire la suite completa con i comandi elencati in `TEST-STATUS-v1.5.0.md`.
