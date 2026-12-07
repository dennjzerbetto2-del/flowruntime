# Test status — FlowRuntime v1.11.0

**Status:** pending user validation.

La generazione dei template effettua compile e simulation locali prima di scrivere i file. I test della release da eseguire sono elencati in `RELEASE-v1.11.0.md`.

Non sono dichiarati PASS per `go test`, race detector, vet o build: l'ambiente di preparazione non disponeva di accesso al Go module proxy e non è stato possibile scaricare le dipendenze mancanti. Eseguire la suite nell'ambiente di sviluppo che dispone delle dipendenze.
