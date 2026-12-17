ALTER TABLE agent_installs ADD COLUMN public_id TEXT;
CREATE UNIQUE INDEX idx_agent_installs_public_id ON agent_installs(public_id);