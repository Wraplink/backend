ALTER TABLE network_sessions DROP CONSTRAINT network_sessions_mode_check;
ALTER TABLE network_sessions ADD CONSTRAINT network_sessions_mode_check CHECK (mode IN ('sni','route','proxy'));
ALTER TABLE network_sessions ADD COLUMN proxy_credential_id uuid REFERENCES proxy_credentials(id) ON DELETE RESTRICT;
ALTER TABLE network_sessions ADD CONSTRAINT network_sessions_proxy_identity_check CHECK (
 (mode='proxy' AND protocol='tcp' AND proxy_credential_id IS NOT NULL)
 OR (mode<>'proxy' AND proxy_credential_id IS NULL)
);
