INSERT INTO agent_certificates (fingerprint, agent_id, expires_at)
SELECT a.certificate_fingerprint, a.id, unixepoch() + 86400
FROM agents a
WHERE a.status IN ('pending', 'approved')
  AND a.certificate_fingerprint <> ''
  AND EXISTS (
      SELECT 1
      FROM agent_installs i
      WHERE i.agent_id = a.id
        AND i.status = 'revoked'
  )
  AND NOT EXISTS (
      SELECT 1
      FROM agent_certificates c
      WHERE c.fingerprint = a.certificate_fingerprint
  )
ON CONFLICT DO NOTHING;
