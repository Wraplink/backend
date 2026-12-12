DROP FUNCTION expire_idle_networks(timestamptz);
DROP INDEX network_sessions_proxy_activity;
DROP VIEW network_authorization_diagnostics;
CREATE OR REPLACE VIEW active_proxy_ip_authorizations AS
SELECT c.id, e.user_id, e.subscription_id, e.client_ip, e.id AS entitlement_id
FROM proxy_credentials c
JOIN network_entitlements e ON e.id=c.entitlement_id AND e.user_id=c.user_id
JOIN user_connection_modes m ON m.user_id=e.user_id AND m.mode='proxy'
WHERE c.revoked_at IS NULL AND e.status='active'
  AND e.last_activity_at >= now()-interval '30 minutes';
DROP TRIGGER session_traffic_activity ON network_sessions;
DROP FUNCTION session_traffic_activity();
DROP TRIGGER edge_settlement_activity ON proxy_usage_reservations;
DROP FUNCTION edge_settlement_activity();
ALTER TABLE network_entitlements DROP COLUMN disconnect_reason;
DROP FUNCTION network_live(timestamptz,timestamptz);
DROP TABLE connection_lifecycle;
