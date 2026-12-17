CREATE TABLE agent_installs (
    id TEXT PRIMARY KEY,
    secret_hash BLOB NOT NULL UNIQUE,
    token_hash BLOB NOT NULL UNIQUE,
    expires_at INTEGER NOT NULL,
    max_downloads INTEGER NOT NULL DEFAULT 1,
    download_count INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'used', 'revoked', 'expired')),
    agent_id TEXT REFERENCES agents(id) ON DELETE SET NULL,
    first_ip TEXT NOT NULL DEFAULT '',
    first_user_agent TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    downloaded_at INTEGER,
    enrolled_at INTEGER,
    revoked_at INTEGER
);

CREATE INDEX idx_agent_installs_status ON agent_installs(status, expires_at);
CREATE INDEX idx_agent_installs_agent ON agent_installs(agent_id);
