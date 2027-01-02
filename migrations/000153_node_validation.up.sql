-- Existing rows retain their current administrative state. Only new registrations
-- from the upgraded handlers explicitly insert pending and disabled together.
SET LOCAL lock_timeout='5s';
ALTER TABLE network_dns_admin
 ADD COLUMN validation text NOT NULL DEFAULT 'legacy' CHECK(validation IN ('legacy','pending','passed','failed')),
 ADD CONSTRAINT dns_validation_gate CHECK(disabled OR validation IN ('legacy','passed'));
ALTER TABLE network_agent_health
 ADD COLUMN validation text NOT NULL DEFAULT 'legacy' CHECK(validation IN ('legacy','pending','passed','failed')),
 ADD CONSTRAINT agent_validation_gate CHECK(proxy_disabled OR validation IN ('legacy','passed'));
CREATE TABLE network_validation_events (
 seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 kind text NOT NULL, node_id text NOT NULL, actor uuid NOT NULL,
 result text NOT NULL CHECK(result IN ('passed','failed')),
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX network_validation_history ON network_validation_events(kind,node_id,seq DESC);
