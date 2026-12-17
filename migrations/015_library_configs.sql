CREATE TABLE library_configs (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE library_config_versions (
    config_id TEXT NOT NULL REFERENCES library_configs(id) ON DELETE CASCADE,
    version INTEGER NOT NULL CHECK (version > 0),
    content_text TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (config_id, version),
    UNIQUE (config_id, content_sha256)
);