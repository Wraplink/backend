CREATE TABLE connection_lifecycle (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    enabled boolean NOT NULL DEFAULT true,
    minutes integer NOT NULL DEFAULT 120 CHECK (minutes BETWEEN 1 AND 525600)
);
INSERT INTO connection_lifecycle DEFAULT VALUES;

-- A missing setting fails closed. Pass an explicit time in boundary tests.
CREATE FUNCTION network_live(activity timestamptz, at_time timestamptz DEFAULT statement_timestamp())
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT NOT enabled OR activity > at_time - make_interval(mins => minutes)
    FROM connection_lifecycle WHERE singleton
$$;

ALTER TABLE network_entitlements ADD COLUMN disconnect_reason text;
-- Do not restore IP access that had already expired under the old policy.
UPDATE network_entitlements SET status='revoked', revoked_at=now(), updated_at=now(), disconnect_reason='IDLE_TIMEOUT'
WHERE status='active' AND last_activity_at < now()-interval '30 minutes';
CREATE OR REPLACE VIEW active_proxy_ip_authorizations AS
SELECT c.id, e.user_id, e.subscription_id, e.client_ip, e.id AS entitlement_id
FROM proxy_credentials c
JOIN network_entitlements e ON e.id=c.entitlement_id AND e.user_id=c.user_id
JOIN user_connection_modes m ON m.user_id=e.user_id AND m.mode='proxy'
WHERE c.revoked_at IS NULL AND e.status='active' AND network_live(e.last_activity_at);

-- Attribute a positive byte delta only to its original network. This also
-- covers short SNI streams and Full Route without a session snapshot.
CREATE FUNCTION edge_settlement_activity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE network_entitlements
    SET last_activity_at=least(NEW.expires_at,statement_timestamp())
    WHERE id=NEW.edge_entitlement_id AND status='active'
      AND last_activity_at < least(NEW.expires_at,statement_timestamp())
      AND network_live(last_activity_at);
    RETURN NULL;
END $$;
CREATE TRIGGER edge_settlement_activity AFTER UPDATE OF settled_at ON proxy_usage_reservations
FOR EACH ROW WHEN (OLD.settled_at IS NULL AND NEW.settled_at IS NOT NULL
 AND NEW.edge_entitlement_id IS NOT NULL AND NEW.activated
 AND (NEW.upload_bytes>0 OR NEW.download_bytes>0))
EXECUTE FUNCTION edge_settlement_activity();

CREATE FUNCTION session_traffic_activity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.upload_bytes <= coalesce(OLD.upload_bytes,0)
       AND NEW.download_bytes <= coalesce(OLD.download_bytes,0) THEN
        RETURN NULL;
    END IF;
    UPDATE network_entitlements e
    SET last_activity_at=least(NEW.last_activity_at,statement_timestamp())
    WHERE e.user_id=NEW.user_id AND e.subscription_id=NEW.subscription_id
      AND e.client_ip=NEW.client_ip AND e.status='active'
      AND e.activated_at<=NEW.connected_at
      AND (NEW.mode<>'proxy' OR EXISTS (SELECT FROM proxy_credentials c
          WHERE c.id=NEW.proxy_credential_id AND c.entitlement_id=e.id))
      AND e.last_activity_at < least(NEW.last_activity_at,statement_timestamp())
      AND network_live(e.last_activity_at);
    RETURN NULL;
END $$;
CREATE TRIGGER session_traffic_activity AFTER INSERT OR UPDATE OF upload_bytes,download_bytes ON network_sessions
FOR EACH ROW EXECUTE FUNCTION session_traffic_activity();

-- No addresses, destinations, credentials or user-entered command reasons.
CREATE VIEW network_authorization_diagnostics AS
SELECT e.id, 'authorization'::text AS scope, e.activated_at, e.last_activity_at,
       s.expires_at AS subscription_expires_at,
       CASE WHEN l.enabled THEN e.last_activity_at + make_interval(mins=>l.minutes) END AS idle_deadline,
       CASE WHEN e.status<>'active' THEN coalesce(e.disconnect_reason,'AUTHORIZATION_REVOKED')
            WHEN u.account_status<>'active' THEN 'AUTHORIZATION_REVOKED'
            WHEN s.expires_at<=now() THEN 'SUBSCRIPTION_EXPIRED'
            WHEN NOT s.unlimited_bandwidth AND s.used_bytes>=s.data_limit_bytes THEN 'BANDWIDTH_EXHAUSTED'
            WHEN s.status<>'active' THEN 'AUTHORIZATION_REVOKED'
            WHEN NOT network_live(e.last_activity_at) THEN 'IDLE_TIMEOUT'
            WHEN m.mode='proxy' AND NOT EXISTS (SELECT FROM ready_proxy_ip_nodes) THEN 'NODE_UNAVAILABLE'
       END AS reason
FROM network_entitlements e JOIN users u ON u.id=e.user_id
JOIN user_subscriptions s ON s.id=e.subscription_id
LEFT JOIN user_connection_modes m ON m.user_id=e.user_id
CROSS JOIN connection_lifecycle l;
CREATE INDEX network_sessions_proxy_activity ON network_sessions
    (proxy_credential_id,subscription_id,client_ip,last_activity_at DESC)
    WHERE state='online' AND proxy_credential_id IS NOT NULL;
