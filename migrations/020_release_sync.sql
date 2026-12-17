CREATE TABLE IF NOT EXISTS github_syncs (
    id TEXT PRIMARY KEY,
    repository TEXT NOT NULL,
    git_ref TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'completed', 'failed')),
    imported_count INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL DEFAULT (unixepoch()),
    finished_at INTEGER
);

CREATE TABLE IF NOT EXISTS monitoring_connectors (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL CHECK (kind IN ('webhook', 'prometheus')),
    config_json TEXT NOT NULL DEFAULT '{}',
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE IF NOT EXISTS monitoring_downtimes (
    id TEXT PRIMARY KEY,
    connector_id TEXT NOT NULL REFERENCES monitoring_connectors(id) ON DELETE CASCADE,
    resource_id TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    ends_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE IF NOT EXISTS monitoring_inventory (
    connector_id TEXT NOT NULL REFERENCES monitoring_connectors(id) ON DELETE CASCADE,
    resource_id TEXT NOT NULL,
    resource_type TEXT NOT NULL DEFAULT 'agent',
    facts_json TEXT NOT NULL DEFAULT '{}',
    last_seen_at INTEGER NOT NULL,
    PRIMARY KEY (connector_id, resource_id)
);

CREATE INDEX IF NOT EXISTS idx_github_syncs_started ON github_syncs(started_at DESC);
CREATE INDEX IF NOT EXISTS idx_monitoring_downtimes_active ON monitoring_downtimes(ends_at);
