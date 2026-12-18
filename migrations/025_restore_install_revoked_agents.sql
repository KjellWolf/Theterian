UPDATE agent_certificates
SET revoked_at = NULL
WHERE agent_id IN (
    SELECT DISTINCT i.agent_id
    FROM agent_installs i
    JOIN agents a ON a.id = i.agent_id
    WHERE i.status = 'revoked'
      AND a.status IN ('pending', 'approved')
)
AND revoked_at IS NOT NULL;
