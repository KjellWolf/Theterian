INSERT INTO groups (id, name, description)
VALUES ('00000000-0000-4000-8000-000000000001', 'Default', 'Default agent group')
ON CONFLICT DO NOTHING;

INSERT INTO agent_groups (agent_id, group_id)
SELECT agents.id, groups.id
FROM agents
JOIN groups ON groups.name = 'Default'
WHERE NOT EXISTS (
    SELECT 1
    FROM agent_groups
    WHERE agent_groups.agent_id = agents.id
)
ON CONFLICT DO NOTHING;
