ALTER TABLE network_agent_health ADD COLUMN diagnostics jsonb NOT NULL DEFAULT '{}'::jsonb;
