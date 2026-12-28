# Configuration catalog storage

The configuration catalog is separate from the execution store. Both drivers create
`flowruntime_config_catalog` idempotently at open. SQLite uses an independent
database path. New database files are created with at most mode 0600 on
POSIX; use a private parent directory and check permissions on existing
databases. The CLI uses `FLOW_CONFIG_STORE_SQLITE`, `FLOW_CONFIG_STORE_DSN`
and `FLOW_CONFIG_STORE_KEY` for this store; PostgreSQL uses the schema selected by the connection's search
path. For a database role without CREATE permission, Ops can pre-create the
table using `migrations/002_flowruntime_config_catalog.sql` and grant the runtime role SELECT,
INSERT, and UPDATE access. The open path uses a transaction-scoped PostgreSQL
advisory lock to serialize concurrent initializations.

A catalog key starts at revision 1. Saving changes only the draft; activation
copies the requested draft into the active snapshot atomically. Use a disposable
PostgreSQL database to run the optional integration test, which leaves its
uniquely named test row in the catalog.
