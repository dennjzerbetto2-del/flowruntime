# Release v1.1.0

Fase 6.6 — Distributed Execution & Coordination.

- Aggiunto `PostgresStore` su `database/sql` con driver pgx.
- Aggiunti lease atomici e fencing token monotoni.
- Aggiunti rinnovo lease, rilascio e checkpoint fenced.
- Integrato il recovery worker periodico nel server.
- Aggiunte variabili ambiente per DSN, identità worker, lease e recovery polling.
- Mantenuto `FileStore` per sviluppo/singola replica.
- AWS, IAM, rete e provisioning EKS restano fuori perimetro.

La suite completa e il test con PostgreSQL reale devono ancora essere eseguiti nell'ambiente di integrazione.
