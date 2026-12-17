CREATE TABLE IF NOT EXISTS play_versions (
    id TEXT PRIMARY KEY,
    play_id TEXT NOT NULL REFERENCES plays(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    name TEXT NOT NULL,
    content_yaml TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (play_id, version)
);

ALTER TABLE tasks ADD COLUMN play_version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE tasks ADD COLUMN content_yaml TEXT;

CREATE INDEX IF NOT EXISTS idx_play_versions_play ON play_versions(play_id, version DESC);
