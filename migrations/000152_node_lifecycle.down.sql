-- Refuse to silently re-admit restricted nodes. Keep the audit archive.
DO $$ BEGIN
 IF EXISTS(SELECT FROM network_dns_admin WHERE disabled) OR EXISTS(SELECT FROM network_agent_health WHERE proxy_capacity IS NULL AND proxy_disabled)
 THEN RAISE EXCEPTION 'Drain restricted nodes and resolve restrictions before downgrade'; END IF;
END $$;
CREATE OR REPLACE VIEW ready_proxy_ip_nodes AS SELECT id FROM network_agent_health WHERE proxy_capacity>0 AND NOT proxy_disabled AND status='online' AND last_seen_at>=now()-interval '45 seconds';
DROP FUNCTION network_node_synced(text,text);
DROP TABLE network_proxy_recovery;
DROP TABLE network_excluded_addresses;
DROP TABLE network_dns_admin;
CREATE TABLE IF NOT EXISTS network_node_events_archive AS SELECT * FROM network_node_events WITH NO DATA;
INSERT INTO network_node_events_archive SELECT * FROM network_node_events;
DROP TABLE network_node_events;
