CREATE TABLE IF NOT EXISTS agent_operations (
    id TEXT PRIMARY KEY,
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('task', 'upgrade')),
    task_run_id TEXT REFERENCES task_runs(id) ON DELETE CASCADE,
    upgrade_agent_id TEXT REFERENCES upgrade_agents(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'grace', 'succeeded', 'failed')),
    sequence_no INTEGER NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    started_at INTEGER,
    finished_at INTEGER,
    reconnect_deadline INTEGER,
    ready_at INTEGER,
    parameters_json TEXT NOT NULL DEFAULT '{}',
    UNIQUE (agent_id, sequence_no),
    UNIQUE (task_run_id),
    UNIQUE (upgrade_agent_id),
    CHECK ((kind = 'task' AND task_run_id IS NOT NULL AND upgrade_agent_id IS NULL) OR (kind = 'upgrade' AND task_run_id IS NULL AND upgrade_agent_id IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_agent_operations_claim ON agent_operations(agent_id, status, sequence_no);

INSERT OR IGNORE INTO agent_operations (id, agent_id, kind, task_run_id, status, sequence_no, created_at, started_at, finished_at)
SELECT 'legacy-task-' || r.id, r.agent_id, 'task', r.id,
       CASE r.status WHEN 'running' THEN 'running' WHEN 'succeeded' THEN 'succeeded' WHEN 'failed' THEN 'failed' ELSE 'queued' END,
       ROW_NUMBER() OVER (PARTITION BY r.agent_id ORDER BY COALESCE(r.started_at, t.created_at), r.id),
       t.created_at, r.started_at, r.finished_at
FROM task_runs r
JOIN tasks t ON t.id = r.task_id;

INSERT OR IGNORE INTO agent_operations (id, agent_id, kind, upgrade_agent_id, status, sequence_no, created_at, started_at, finished_at)
SELECT 'legacy-upgrade-' || ua.id, ua.agent_id, 'upgrade', ua.id,
       CASE ua.status WHEN 'running' THEN 'running' WHEN 'finished' THEN 'succeeded' WHEN 'error' THEN 'failed' ELSE 'queued' END,
       (SELECT COUNT(*) FROM agent_operations existing WHERE existing.agent_id = ua.agent_id) + ROW_NUMBER() OVER (PARTITION BY ua.agent_id ORDER BY u.created_at, ua.id),
       u.created_at, ua.started_at, ua.finished_at
FROM upgrade_agents ua
JOIN upgrades u ON u.id = ua.upgrade_id;
