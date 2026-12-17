CREATE TABLE IF NOT EXISTS library_modules (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE IF NOT EXISTS library_module_versions (
    id TEXT PRIMARY KEY,
    module_id TEXT NOT NULL REFERENCES library_modules(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    content_yaml TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (module_id, version)
);

CREATE TABLE IF NOT EXISTS library_runbooks (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    play_id TEXT NOT NULL UNIQUE REFERENCES plays(id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE IF NOT EXISTS library_runbook_versions (
    id TEXT PRIMARY KEY,
    runbook_id TEXT NOT NULL REFERENCES library_runbooks(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    content_yaml TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE (runbook_id, version)
);

CREATE TABLE IF NOT EXISTS library_runbook_module_refs (
    runbook_id TEXT NOT NULL,
    version INTEGER NOT NULL,
    module_version_id TEXT NOT NULL REFERENCES library_module_versions(id) ON DELETE RESTRICT,
    PRIMARY KEY (runbook_id, version, module_version_id),
    FOREIGN KEY (runbook_id, version) REFERENCES library_runbook_versions(runbook_id, version) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_library_module_versions_module ON library_module_versions(module_id, version DESC);
CREATE INDEX IF NOT EXISTS idx_library_runbook_versions_runbook ON library_runbook_versions(runbook_id, version DESC);
