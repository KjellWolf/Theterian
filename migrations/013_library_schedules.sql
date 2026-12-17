CREATE TABLE IF NOT EXISTS library_schedules (
    id TEXT PRIMARY KEY,
    runbook_name TEXT NOT NULL,
    runbook_version INTEGER NOT NULL DEFAULT 0,
    target_type TEXT NOT NULL CHECK (target_type IN ('agent', 'group')),
    target_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('once', 'recurring')),
    recurrence TEXT NOT NULL DEFAULT '' CHECK (recurrence IN ('', 'daily', 'every_n_days', 'weekly')),
    run_at INTEGER NOT NULL,
    interval_days INTEGER NOT NULL DEFAULT 0,
    weekdays TEXT NOT NULL DEFAULT '',
    run_time TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    next_run_at INTEGER NOT NULL DEFAULT 0,
    last_run_at INTEGER NOT NULL DEFAULT 0,
    last_task_id TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE INDEX IF NOT EXISTS idx_library_schedules_due ON library_schedules(enabled, next_run_at);
