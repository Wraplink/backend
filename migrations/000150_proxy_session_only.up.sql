ALTER TABLE proxy_credentials ADD COLUMN IF NOT EXISTS proxy_node_id text, ADD COLUMN IF NOT EXISTS proxy_protocol text;
-- End all pre-cutover identities. Preserve ledger references and hashes.
UPDATE proxy_credentials SET revoked_at=now() WHERE revoked_at IS NULL;
ALTER TABLE proxy_credentials ADD CONSTRAINT proxy_active_session_only CHECK
 (revoked_at IS NOT NULL OR (entitlement_id IS NOT NULL AND proxy_node_id IS NOT NULL
  AND proxy_protocol IS NOT NULL AND proxy_protocol IN ('http','https','plain','tls') AND proxy_node_id <> '' AND custom_username IS NULL AND custom_password_hash IS NULL));
ALTER TABLE proxy_credentials ADD COLUMN IF NOT EXISTS applied_at timestamptz;
CREATE INDEX IF NOT EXISTS proxy_pending_node_idx ON proxy_credentials(proxy_node_id,created_at)
 WHERE revoked_at IS NULL AND applied_at IS NULL;
CREATE OR REPLACE VIEW active_proxy_ip_authorizations AS
SELECT c.id,e.user_id,e.subscription_id,e.client_ip,e.id AS entitlement_id
FROM proxy_credentials c JOIN network_entitlements e ON e.id=c.entitlement_id AND e.user_id=c.user_id
JOIN user_connection_modes m ON m.user_id=e.user_id AND m.mode='proxy'
WHERE c.revoked_at IS NULL AND c.applied_at IS NOT NULL AND e.status='active' AND network_live(e.last_activity_at);
-- An older backend must not issue a ticket for another ready node.
CREATE FUNCTION enforce_proxy_binding() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NOT EXISTS (SELECT FROM active_proxy_ip_authorizations a JOIN proxy_credentials c ON c.id=a.id
 WHERE a.id=NEW.credential_id AND a.subscription_id=NEW.subscription_id AND c.proxy_node_id=NEW.node_id)
 THEN RAISE EXCEPTION 'invalid proxy session'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER proxy_binding BEFORE INSERT ON proxy_tunnel_tickets FOR EACH ROW EXECUTE FUNCTION enforce_proxy_binding();
-- All registered session-only nodes have TLS listeners, including those with
-- no optional plaintext listener. Require a fresh post-cutover registration.
UPDATE network_agent_health SET status='offline' WHERE proxy_capacity>0;
CREATE OR REPLACE VIEW ready_proxy_ip_nodes AS
SELECT id FROM network_agent_health WHERE proxy_capacity>0 AND NOT proxy_disabled
 AND status='online' AND last_seen_at>=now()-interval '45 seconds';
ALTER TABLE network_ip_approvals ADD COLUMN IF NOT EXISTS proxy_node_id text,
 ADD COLUMN IF NOT EXISTS proxy_protocol text;
