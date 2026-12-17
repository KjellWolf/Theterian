-- Initial PostgreSQL schema, corresponding to SQLite migrations 001 through 023.
CREATE FUNCTION unixepoch() RETURNS BIGINT LANGUAGE SQL STABLE AS 'SELECT floor(extract(epoch FROM statement_timestamp()))::bigint';

CREATE FUNCTION json_extract(value TEXT, path TEXT) RETURNS TEXT LANGUAGE SQL IMMUTABLE AS $$ SELECT value::jsonb #>> string_to_array(substr(path, 3), '.') $$;

CREATE FUNCTION json_each(src TEXT, path TEXT) RETURNS TABLE(value TEXT) LANGUAGE SQL IMMUTABLE AS $$ SELECT jsonb_array_elements_text(src::jsonb #> string_to_array(substr(path, 3), '.')) $$;

CREATE FUNCTION group_concat_step(state TEXT, value TEXT, separator TEXT) RETURNS TEXT LANGUAGE SQL IMMUTABLE AS $$ SELECT CASE WHEN value IS NULL THEN state WHEN state IS NULL THEN value ELSE state || separator || value END $$;

CREATE AGGREGATE group_concat(TEXT, TEXT) (SFUNC = group_concat_step, STYPE = TEXT);

CREATE TABLE agents (
    id TEXT PRIMARY KEY,
    display_name TEXT NOT NULL,
    hostname TEXT NOT NULL,
    primary_ip TEXT NOT NULL,
    agent_version TEXT NOT NULL,
    certificate_subject TEXT NOT NULL,
    certificate_fingerprint TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'offline', 'active')),
    last_seen_at BIGINT,
    approved_at BIGINT,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE groups (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    parent_id TEXT REFERENCES groups(id) ON DELETE SET NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch()),
    CHECK (parent_id IS NULL OR parent_id <> id)
);

CREATE TABLE agent_groups (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    PRIMARY KEY (agent_id, group_id)
);

CREATE TABLE plays (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    source_type TEXT NOT NULL CHECK (source_type IN ('local', 'github')),
    repository TEXT,
    git_ref TEXT,
    file_path TEXT,
    content_yaml TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    enabled BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE tasks (
    id TEXT PRIMARY KEY,
    play_id TEXT NOT NULL REFERENCES plays(id) ON DELETE RESTRICT,
    status TEXT NOT NULL CHECK (status IN ('queued', 'assigned', 'running', 'succeeded', 'failed', 'cancelled')),
    target_type TEXT NOT NULL CHECK (target_type IN ('group', 'agent')),
    target_id TEXT NOT NULL,
    parameters_json TEXT NOT NULL DEFAULT '{}',
    created_by TEXT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    started_at BIGINT,
    finished_at BIGINT
, play_version BIGINT NOT NULL DEFAULT 1, content_yaml TEXT);

CREATE TABLE task_runs (
    id TEXT PRIMARY KEY,
    task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE RESTRICT,
    status TEXT NOT NULL CHECK (status IN ('assigned', 'running', 'succeeded', 'failed', 'cancelled')),
    lease_until BIGINT,
    started_at BIGINT,
    finished_at BIGINT,
    exit_code BIGINT,
    result_json TEXT NOT NULL DEFAULT '{}'
, batch_no BIGINT NOT NULL DEFAULT 1);

CREATE TABLE task_logs (
    id BIGSERIAL PRIMARY KEY,
    task_run_id TEXT NOT NULL REFERENCES task_runs(id) ON DELETE CASCADE,
    sequence_no BIGINT NOT NULL,
    stream TEXT NOT NULL CHECK (stream IN ('stdout', 'stderr', 'system')),
    level TEXT NOT NULL DEFAULT 'info',
    message TEXT NOT NULL,
    context_json TEXT NOT NULL DEFAULT '{}',
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    UNIQUE (task_run_id, sequence_no)
);

CREATE TABLE pdf_reports (
    id TEXT PRIMARY KEY,
    task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL,
    task_run_id TEXT REFERENCES task_runs(id) ON DELETE SET NULL,
    play_name_snapshot TEXT NOT NULL,
    file_path TEXT NOT NULL,
    file_size BIGINT NOT NULL,
    sha256 TEXT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    retention_until BIGINT
);

CREATE TABLE settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE certificates (
    id TEXT PRIMARY KEY,
    agent_id TEXT REFERENCES agents(id) ON DELETE CASCADE,
    certificate_type TEXT NOT NULL CHECK (certificate_type IN ('server', 'agent')),
    serial_number TEXT NOT NULL UNIQUE,
    fingerprint_sha256 TEXT NOT NULL UNIQUE,
    subject TEXT NOT NULL,
    not_before BIGINT NOT NULL,
    not_after BIGINT NOT NULL,
    issued_at BIGINT NOT NULL DEFAULT (unixepoch()),
    revoked_at BIGINT,
    revoke_reason TEXT,
    status TEXT NOT NULL CHECK (status IN ('active', 'expired', 'revoked')),
    CHECK (not_after > not_before),
    CHECK ((certificate_type = 'agent' AND agent_id IS NOT NULL) OR (certificate_type = 'server' AND agent_id IS NULL))
);

CREATE TABLE upgrades (
    id TEXT PRIMARY KEY,
    status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'finished', 'error')),
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE upgrade_agents (
    id TEXT PRIMARY KEY,
    upgrade_id TEXT NOT NULL REFERENCES upgrades(id) ON DELETE CASCADE,
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'finished', 'error')),
    error TEXT NOT NULL DEFAULT '',
    started_at BIGINT,
    finished_at BIGINT,
    UNIQUE (upgrade_id, agent_id)
);

CREATE TABLE play_versions (
    id TEXT PRIMARY KEY,
    play_id TEXT NOT NULL REFERENCES plays(id) ON DELETE CASCADE,
    version BIGINT NOT NULL,
    name TEXT NOT NULL,
    content_yaml TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    UNIQUE (play_id, version)
);

CREATE TABLE build_versions (
    build_id TEXT PRIMARY KEY,
    version TEXT NOT NULL UNIQUE,
    created_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE agent_operations (
    id TEXT PRIMARY KEY,
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('task', 'upgrade')),
    task_run_id TEXT REFERENCES task_runs(id) ON DELETE CASCADE,
    upgrade_agent_id TEXT REFERENCES upgrade_agents(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'grace', 'succeeded', 'failed')),
    sequence_no BIGINT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    started_at BIGINT,
    finished_at BIGINT,
    reconnect_deadline BIGINT,
    ready_at BIGINT,
    parameters_json TEXT NOT NULL DEFAULT '{}',
    UNIQUE (agent_id, sequence_no),
    UNIQUE (task_run_id),
    UNIQUE (upgrade_agent_id),
    CHECK ((kind = 'task' AND task_run_id IS NOT NULL AND upgrade_agent_id IS NULL) OR (kind = 'upgrade' AND task_run_id IS NULL AND upgrade_agent_id IS NOT NULL))
);

CREATE TABLE library_modules (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE library_module_versions (
    id TEXT PRIMARY KEY,
    module_id TEXT NOT NULL REFERENCES library_modules(id) ON DELETE CASCADE,
    version BIGINT NOT NULL,
    content_yaml TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    UNIQUE (module_id, version)
);

CREATE TABLE library_runbooks (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    play_id TEXT NOT NULL UNIQUE REFERENCES plays(id) ON DELETE RESTRICT,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE library_runbook_versions (
    id TEXT PRIMARY KEY,
    runbook_id TEXT NOT NULL REFERENCES library_runbooks(id) ON DELETE CASCADE,
    version BIGINT NOT NULL,
    content_yaml TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    UNIQUE (runbook_id, version)
);

CREATE TABLE library_runbook_module_refs (
    runbook_id TEXT NOT NULL,
    version BIGINT NOT NULL,
    module_version_id TEXT NOT NULL REFERENCES library_module_versions(id) ON DELETE RESTRICT,
    PRIMARY KEY (runbook_id, version, module_version_id),
    FOREIGN KEY (runbook_id, version) REFERENCES library_runbook_versions(runbook_id, version) ON DELETE CASCADE
);

CREATE TABLE library_schedules (
    id TEXT PRIMARY KEY,
    runbook_name TEXT NOT NULL,
    runbook_version BIGINT NOT NULL DEFAULT 0,
    target_type TEXT NOT NULL CHECK (target_type IN ('agent', 'group')),
    target_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('once', 'recurring')),
    recurrence TEXT NOT NULL DEFAULT '' CHECK (recurrence IN ('', 'daily', 'every_n_days', 'weekly')),
    run_at BIGINT NOT NULL,
    interval_days BIGINT NOT NULL DEFAULT 0,
    weekdays TEXT NOT NULL DEFAULT '',
    run_time TEXT NOT NULL DEFAULT '',
    enabled BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    next_run_at BIGINT NOT NULL DEFAULT 0,
    last_run_at BIGINT NOT NULL DEFAULT 0,
    last_task_id TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE library_configs (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE "library_config_versions" (
    config_id TEXT NOT NULL REFERENCES library_configs(id) ON DELETE CASCADE,
    version BIGINT NOT NULL CHECK (version > 0),
    content_text TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    filename TEXT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (config_id, version),
    UNIQUE (config_id, content_sha256, filename)
);

CREATE TABLE auth_admin (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    created_at BIGINT NOT NULL
);

CREATE TABLE auth_bootstrap (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    token_hash BYTEA NOT NULL,
    expires_at BIGINT NOT NULL
);

CREATE TABLE auth_sessions (
    token_hash BYTEA PRIMARY KEY,
    expires_at BIGINT NOT NULL,
    created_at BIGINT NOT NULL
);

CREATE TABLE auth_rate_limits (
    action TEXT PRIMARY KEY,
    window_start BIGINT NOT NULL,
    attempts BIGINT NOT NULL
);

CREATE TABLE enrollment_tokens (
    token_hash BYTEA PRIMARY KEY,
    expires_at BIGINT NOT NULL,
    used_at BIGINT,
    created_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE agent_certificates (
    fingerprint TEXT PRIMARY KEY,
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    expires_at BIGINT NOT NULL,
    revoked_at BIGINT,
    created_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE notification_channels (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('smtp', 'webhook', 'telegram')),
    enabled BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    config_json TEXT NOT NULL DEFAULT '{}',
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE notification_secrets (
    channel_id TEXT NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    secret_name TEXT NOT NULL,
    secret_value TEXT NOT NULL,
    updated_at BIGINT NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (channel_id, secret_name)
);

CREATE TABLE notification_events (
    id TEXT PRIMARY KEY,
    event_key TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL,
    aggregate_type TEXT NOT NULL,
    aggregate_id TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    occurred_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE notification_deliveries (
    event_id TEXT NOT NULL REFERENCES notification_events(id) ON DELETE CASCADE,
    channel_id TEXT NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sending', 'delivered', 'failed')),
    attempts BIGINT NOT NULL DEFAULT 0,
    next_attempt_at BIGINT NOT NULL DEFAULT (unixepoch()),
    lease_until BIGINT,
    last_error TEXT,
    delivered_at BIGINT,
    PRIMARY KEY (event_id, channel_id)
);

CREATE TABLE github_syncs (
    id TEXT PRIMARY KEY,
    repository TEXT NOT NULL,
    git_ref TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'completed', 'failed')),
    imported_count BIGINT NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '',
    started_at BIGINT NOT NULL DEFAULT (unixepoch()),
    finished_at BIGINT
);

CREATE TABLE monitoring_connectors (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL CHECK (kind IN ('webhook', 'prometheus')),
    config_json TEXT NOT NULL DEFAULT '{}',
    enabled BIGINT NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    updated_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE monitoring_downtimes (
    id TEXT PRIMARY KEY,
    connector_id TEXT NOT NULL REFERENCES monitoring_connectors(id) ON DELETE CASCADE,
    resource_id TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    started_at BIGINT NOT NULL,
    ends_at BIGINT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE monitoring_inventory (
    connector_id TEXT NOT NULL REFERENCES monitoring_connectors(id) ON DELETE CASCADE,
    resource_id TEXT NOT NULL,
    resource_type TEXT NOT NULL DEFAULT 'agent',
    facts_json TEXT NOT NULL DEFAULT '{}',
    last_seen_at BIGINT NOT NULL,
    PRIMARY KEY (connector_id, resource_id)
);

CREATE TABLE agent_installs (
    id TEXT PRIMARY KEY,
    secret_hash BYTEA NOT NULL UNIQUE,
    token_hash BYTEA NOT NULL UNIQUE,
    expires_at BIGINT NOT NULL,
    max_downloads BIGINT NOT NULL DEFAULT 1,
    download_count BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'used', 'revoked', 'expired')),
    agent_id TEXT REFERENCES agents(id) ON DELETE SET NULL,
    first_ip TEXT NOT NULL DEFAULT '',
    first_user_agent TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL DEFAULT (unixepoch()),
    downloaded_at BIGINT,
    enrolled_at BIGINT,
    revoked_at BIGINT
, target_group_ids_json TEXT NOT NULL DEFAULT '[]', target_tags_json TEXT NOT NULL DEFAULT '[]', public_id TEXT);

CREATE INDEX idx_agents_status ON agents(status);

CREATE INDEX idx_agent_groups_group ON agent_groups(group_id);

CREATE INDEX idx_tasks_status ON tasks(status);

CREATE INDEX idx_task_runs_task ON task_runs(task_id);

CREATE INDEX idx_task_logs_run_sequence ON task_logs(task_run_id, sequence_no);

CREATE INDEX idx_pdf_reports_created_name ON pdf_reports(created_at DESC, play_name_snapshot);

CREATE INDEX idx_certificates_agent_status ON certificates(agent_id, status);

CREATE INDEX idx_certificates_expiry ON certificates(not_after, status);

CREATE INDEX idx_upgrade_agents_upgrade ON upgrade_agents(upgrade_id, status);

CREATE INDEX idx_play_versions_play ON play_versions(play_id, version DESC);

CREATE INDEX idx_agent_operations_claim ON agent_operations(agent_id, status, sequence_no);

CREATE INDEX idx_library_module_versions_module ON library_module_versions(module_id, version DESC);

CREATE INDEX idx_library_runbook_versions_runbook ON library_runbook_versions(runbook_id, version DESC);

CREATE INDEX idx_library_schedules_due ON library_schedules(enabled, next_run_at);

CREATE INDEX auth_sessions_expires_at ON auth_sessions (expires_at);

CREATE INDEX idx_agent_certificates_agent ON agent_certificates(agent_id);

CREATE INDEX idx_notification_deliveries_due
    ON notification_deliveries(status, next_attempt_at);

CREATE INDEX idx_github_syncs_started ON github_syncs(started_at DESC);

CREATE INDEX idx_monitoring_downtimes_active ON monitoring_downtimes(ends_at);

CREATE INDEX idx_agent_installs_status ON agent_installs(status, expires_at);

CREATE INDEX idx_agent_installs_agent ON agent_installs(agent_id);

CREATE UNIQUE INDEX idx_agent_installs_public_id ON agent_installs(public_id);

INSERT INTO settings (key, value) VALUES ('agent_timeout_minutes', '15');

INSERT INTO settings (key, value) VALUES ('cve_scan_interval_hours', '24');

INSERT INTO settings (key, value) VALUES ('server_address', '127.0.0.1');

INSERT INTO settings (key, value) VALUES ('task_timeout_minutes', '60');
