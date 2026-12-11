CREATE OR REPLACE VIEW ready_proxy_ip_nodes AS
SELECT n.id
FROM network_agent_health n
LEFT JOIN proxy_node_endpoints e ON e.node_id=n.id
WHERE n.proxy_http_port>0 AND NOT n.proxy_disabled AND n.status='online'
  AND n.last_seen_at>=now()-interval '45 seconds'
  AND (e.node_id IS NULL OR e.http_port=n.proxy_http_port);

ALTER TABLE network_agent_health DROP COLUMN proxy_socks5_port;
