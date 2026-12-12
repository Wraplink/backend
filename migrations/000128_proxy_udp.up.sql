ALTER TABLE network_agent_health ADD COLUMN proxy_socks5_udp boolean NOT NULL DEFAULT false;
ALTER TABLE network_sessions DROP CONSTRAINT network_sessions_proxy_identity_check;
ALTER TABLE network_sessions ADD CONSTRAINT network_sessions_proxy_identity_check CHECK (
    (mode='proxy' AND protocol IN ('tcp','udp') AND proxy_credential_id IS NOT NULL)
    OR (mode<>'proxy' AND proxy_credential_id IS NULL)
);
