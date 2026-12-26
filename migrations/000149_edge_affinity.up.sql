CREATE SEQUENCE network_edge_rotation;
ALTER TABLE network_domain_policy_revision ADD COLUMN edge_settings jsonb NOT NULL DEFAULT
'{"enabled":false,"strategy":"session","automatic":true,"timeout":30,"cooldown":60,"failures":1,"recovery":1,"attempts":5,"draining":[]}';
CREATE TABLE network_edge_affinity (
 entitlement_id uuid REFERENCES network_entitlements(id) ON DELETE CASCADE,
 scope text NOT NULL,
 agent_id text NOT NULL,
 switches integer NOT NULL DEFAULT 0,
 selected_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (entitlement_id,scope)
);
CREATE INDEX network_edge_load ON network_edge_affinity(agent_id);
CREATE TABLE network_edge_settings_audit (
 revision bigint PRIMARY KEY, actor uuid NOT NULL, settings jsonb NOT NULL,
 changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE FUNCTION release_edge_affinity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 DELETE FROM network_edge_affinity WHERE entitlement_id=NEW.id;
 RETURN NEW;
END $$;
CREATE TRIGGER release_edge_affinity AFTER UPDATE OF status ON network_entitlements
 FOR EACH ROW WHEN (NEW.status <> 'active') EXECUTE FUNCTION release_edge_affinity();

ALTER TABLE network_agent_health ADD COLUMN edge_heartbeats integer NOT NULL DEFAULT 1;
CREATE FUNCTION track_edge_recovery() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE timeout_seconds integer;
BEGIN
 SELECT (edge_settings->>'timeout')::integer INTO timeout_seconds
 FROM network_domain_policy_revision WHERE singleton;
 NEW.edge_heartbeats := CASE WHEN OLD.status='online'
 AND NEW.last_seen_at-OLD.last_seen_at <= timeout_seconds * interval '1 second'
 THEN least(OLD.edge_heartbeats+1, 10) ELSE 1 END;
 RETURN NEW;
END $$;
CREATE TRIGGER track_edge_recovery BEFORE UPDATE OF last_seen_at ON network_agent_health
 FOR EACH ROW WHEN (NEW.proxy_capacity IS NULL) EXECUTE FUNCTION track_edge_recovery();
