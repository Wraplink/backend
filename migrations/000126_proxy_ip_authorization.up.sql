ALTER TABLE network_agent_health
    ADD COLUMN proxy_http_port integer NOT NULL DEFAULT 0 CHECK (proxy_http_port BETWEEN 0 AND 65535),
    ADD COLUMN proxy_disabled boolean NOT NULL DEFAULT false;

ALTER TABLE proxy_credentials ADD COLUMN entitlement_id uuid REFERENCES network_entitlements(id) ON DELETE CASCADE;
CREATE UNIQUE INDEX proxy_credentials_active_entitlement_idx
    ON proxy_credentials(entitlement_id) WHERE entitlement_id IS NOT NULL AND revoked_at IS NULL;
DROP INDEX proxy_credentials_active_user_idx;
CREATE UNIQUE INDEX proxy_credentials_active_user_idx
    ON proxy_credentials(user_id) WHERE revoked_at IS NULL AND entitlement_id IS NULL;

CREATE VIEW active_proxy_ip_authorizations AS
SELECT c.id, e.user_id, e.subscription_id, e.client_ip, e.id AS entitlement_id
FROM proxy_credentials c
JOIN network_entitlements e ON e.id=c.entitlement_id AND e.user_id=c.user_id
JOIN user_connection_modes m ON m.user_id=e.user_id AND m.mode='proxy'
WHERE c.revoked_at IS NULL AND e.status='active'
  AND e.last_activity_at >= now()-interval '30 minutes';

CREATE TABLE proxy_node_endpoints (
    node_id text PRIMARY KEY REFERENCES network_agent_health(id) ON DELETE CASCADE,
    host text NOT NULL,
    public_ipv4 inet CHECK (family(public_ipv4)=4 AND masklen(public_ipv4)=32),
    http_port integer NOT NULL CHECK (http_port BETWEEN 0 AND 65535),
    https_port integer NOT NULL CHECK (https_port BETWEEN 1 AND 65535),
    socks_port integer NOT NULL CHECK (socks_port BETWEEN 1 AND 65535),
    CHECK (http_port=0 OR public_ipv4 IS NOT NULL)
);

CREATE VIEW ready_proxy_ip_nodes AS
SELECT n.id
FROM network_agent_health n
LEFT JOIN proxy_node_endpoints e ON e.node_id=n.id
WHERE n.proxy_http_port>0 AND NOT n.proxy_disabled AND n.status='online'
  AND n.last_seen_at>=now()-interval '45 seconds'
  AND (e.node_id IS NULL OR e.http_port=n.proxy_http_port);
