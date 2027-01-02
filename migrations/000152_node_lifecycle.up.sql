-- Reuse the existing proxy flag for every agent so old proxy readers stay safe.
COMMENT ON COLUMN network_agent_health.proxy_disabled IS 'Administrative exclusion for all agent capabilities';
CREATE TABLE network_dns_admin (id text PRIMARY KEY, addresses text[] NOT NULL, region text NOT NULL DEFAULT '', last_seen_at timestamptz NOT NULL DEFAULT now(), disabled boolean NOT NULL DEFAULT false);
CREATE TABLE network_excluded_addresses (
 agent_id text NOT NULL REFERENCES network_agent_health(id) ON DELETE CASCADE,
 address inet NOT NULL, PRIMARY KEY(agent_id,address)
);
CREATE TABLE network_node_events (
 seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 kind text NOT NULL, node_id text NOT NULL, disabled boolean NOT NULL,
 actor uuid NOT NULL, reason text NOT NULL, changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 sessions bigint NOT NULL, routes bigint NOT NULL, allocations bigint NOT NULL
);
CREATE INDEX network_node_events_latest ON network_node_events(kind,node_id,seq DESC);
CREATE TABLE network_proxy_recovery (
 entitlement_id uuid PRIMARY KEY REFERENCES network_entitlements(id) ON DELETE CASCADE,
 region text NOT NULL, protocol text NOT NULL, queued_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE network_node_events ADD COLUMN applied_at timestamptz;
CREATE FUNCTION network_node_synced(k text,n text) RETURNS boolean LANGUAGE sql STABLE AS $$
 SELECT coalesce((SELECT applied_at IS NOT NULL FROM network_node_events
 WHERE kind=k AND node_id=n ORDER BY seq DESC LIMIT 1),true)
$$;
CREATE OR REPLACE VIEW ready_proxy_ip_nodes AS
SELECT id FROM network_agent_health WHERE proxy_capacity>0 AND NOT proxy_disabled
 AND status='online' AND last_seen_at>=now()-interval '45 seconds' AND network_node_synced('proxy',id);
