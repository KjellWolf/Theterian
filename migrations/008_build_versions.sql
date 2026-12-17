CREATE TABLE IF NOT EXISTS build_versions (
    build_id TEXT PRIMARY KEY,
    version TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);