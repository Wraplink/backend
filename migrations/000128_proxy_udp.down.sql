-- Keep historical UDP sessions intact. Old binaries continue to read them.
ALTER TABLE network_agent_health DROP COLUMN proxy_socks5_udp;
