ALTER TABLE agent_installs ADD COLUMN target_group_ids_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE agent_installs ADD COLUMN target_tags_json TEXT NOT NULL DEFAULT '[]';
