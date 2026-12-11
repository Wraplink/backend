ALTER TABLE network_agent_health
    ADD COLUMN proxy_socks5_port integer NOT NULL DEFAULT 0 CHECK (proxy_socks5_port BETWEEN 0 AND 65535);

CREATE OR REPLACE VIEW ready_proxy_ip_nodes AS
SELECT n.id
FROM network_agent_health n
LEFT JOIN proxy_node_endpoints e ON e.node_id=n.id
WHERE NOT n.proxy_disabled AND n.status='online'
  AND n.last_seen_at>=now()-interval '45 seconds'
  AND ((n.proxy_http_port>0 AND (e.node_id IS NULL OR e.http_port=n.proxy_http_port))
    OR n.proxy_socks5_port>0);
