-- Optional configuration catalog. Independent from the execution store.
CREATE TABLE IF NOT EXISTS flowruntime_config_catalog (
    catalog_key TEXT PRIMARY KEY NOT NULL,
    draft_revision BIGINT NOT NULL CHECK (draft_revision >= 1),
    active_revision BIGINT NOT NULL CHECK (active_revision >= 1 AND active_revision <= draft_revision),
    draft_bundle TEXT NOT NULL,
    active_bundle TEXT NOT NULL
);
