CREATE TABLE IF NOT EXISTS upgrades (
    id TEXT PRIMARY KEY,
    status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'finished', 'error')),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE IF NOT EXISTS upgrade_agents (
    id TEXT PRIMARY KEY,
    upgrade_id TEXT NOT NULL REFERENCES upgrades(id) ON DELETE CASCADE,
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'finished', 'error')),
    error TEXT NOT NULL DEFAULT '',
    started_at INTEGER,
    finished_at INTEGER,
    UNIQUE (upgrade_id, agent_id)
);

CREATE INDEX IF NOT EXISTS idx_upgrade_agents_upgrade ON upgrade_agents(upgrade_id, status);