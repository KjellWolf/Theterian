CREATE TABLE IF NOT EXISTS playbook_schedules (
    id TEXT PRIMARY KEY,
    play_id TEXT NOT NULL REFERENCES plays(id) ON DELETE CASCADE,
    schedule_type TEXT NOT NULL CHECK (schedule_type IN ('once', 'recurring')),
    target_type TEXT NOT NULL CHECK (target_type IN ('agent', 'group')),
    target_id TEXT NOT NULL,
    run_at INTEGER,
    interval_days INTEGER,
    weekday INTEGER,
    run_time TEXT,
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    next_run_at INTEGER,
    last_run_at INTEGER,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK ((schedule_type = 'once' AND run_at IS NOT NULL AND interval_days IS NULL AND weekday IS NULL AND run_time IS NULL) OR (schedule_type = 'recurring' AND run_at IS NULL AND interval_days IS NOT NULL AND interval_days > 0 AND weekday BETWEEN 0 AND 6 AND run_time IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_playbook_schedules_due ON playbook_schedules(enabled, next_run_at);