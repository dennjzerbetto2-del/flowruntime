# Test status — FlowRuntime v1.12.0

**Status:** pending user validation.

La Fase 10.6 è documentale. La baseline v1.11.0 era stata validata dall'utente. Per v1.12.0 eseguire i controlli riportati in `RELEASE-v1.12.0.md` nell'ambiente Go del progetto. Non sono dichiarati nuovi risultati PASS in assenza dell'output di esecuzione.


## Candidate correction

La prima candidate riportava erroneamente `1.11.0` nel valore `cliVersion`. Il valore è stato corretto a `1.12.0`; ripetere la suite completa e verificare `flow version` sul pacchetto corretto.
