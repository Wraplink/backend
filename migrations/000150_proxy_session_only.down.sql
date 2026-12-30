ALTER TABLE proxy_credentials DROP CONSTRAINT proxy_active_session_only;
-- Keep node history. Never restore revoked secrets.
DROP TRIGGER proxy_binding ON proxy_tunnel_tickets;
DROP FUNCTION enforce_proxy_binding();
CREATE OR REPLACE VIEW active_proxy_ip_authorizations AS
SELECT c.id, e.user_id, e.subscription_id, e.client_ip, e.id AS entitlement_id
FROM proxy_credentials c
JOIN network_entitlements e ON e.id=c.entitlement_id AND e.user_id=c.user_id
JOIN user_connection_modes m ON m.user_id=e.user_id AND m.mode='proxy'
WHERE c.revoked_at IS NULL AND e.status='active' AND network_live(e.last_activity_at);
CREATE OR REPLACE VIEW ready_proxy_ip_nodes AS
SELECT n.id
FROM network_agent_health n
LEFT JOIN proxy_node_endpoints e ON e.node_id=n.id
WHERE NOT n.proxy_disabled AND n.status='online'
  AND n.last_seen_at>=now()-interval '45 seconds'
  AND ((n.proxy_http_port>0 AND (e.node_id IS NULL OR e.http_port=n.proxy_http_port))
    OR n.proxy_socks5_port>0);
