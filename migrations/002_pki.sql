CREATE TABLE IF NOT EXISTS certificates (
    id TEXT PRIMARY KEY,
    agent_id TEXT REFERENCES agents(id) ON DELETE CASCADE,
    certificate_type TEXT NOT NULL CHECK (certificate_type IN ('server', 'agent')),
    serial_number TEXT NOT NULL UNIQUE,
    fingerprint_sha256 TEXT NOT NULL UNIQUE,
    subject TEXT NOT NULL,
    not_before INTEGER NOT NULL,
    not_after INTEGER NOT NULL,
    issued_at INTEGER NOT NULL DEFAULT (unixepoch()),
    revoked_at INTEGER,
    revoke_reason TEXT,
    status TEXT NOT NULL CHECK (status IN ('active', 'expired', 'revoked')),
    CHECK (not_after > not_before),
    CHECK ((certificate_type = 'agent' AND agent_id IS NOT NULL) OR (certificate_type = 'server' AND agent_id IS NULL))
);

CREATE INDEX IF NOT EXISTS idx_certificates_agent_status ON certificates(agent_id, status);
CREATE INDEX IF NOT EXISTS idx_certificates_expiry ON certificates(not_after, status);