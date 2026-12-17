CREATE TABLE library_config_versions_new (
    config_id TEXT NOT NULL REFERENCES library_configs(id) ON DELETE CASCADE,
    version INTEGER NOT NULL CHECK (version > 0),
    content_text TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    filename TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (config_id, version),
    UNIQUE (config_id, content_sha256, filename)
);

INSERT INTO library_config_versions_new (config_id, version, content_text, content_sha256, filename, created_at)
SELECT v.config_id, v.version, v.content_text, v.content_sha256, c.name, v.created_at
FROM library_config_versions v JOIN library_configs c ON c.id = v.config_id;

DROP TABLE library_config_versions;
ALTER TABLE library_config_versions_new RENAME TO library_config_versions;