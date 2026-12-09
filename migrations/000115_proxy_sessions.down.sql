DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM network_sessions WHERE mode='proxy') THEN
  RAISE EXCEPTION 'Cannot roll back while proxy session history exists';
 END IF;
END $$;
ALTER TABLE network_sessions DROP CONSTRAINT network_sessions_proxy_identity_check;
ALTER TABLE network_sessions DROP COLUMN proxy_credential_id;
ALTER TABLE network_sessions DROP CONSTRAINT network_sessions_mode_check;
ALTER TABLE network_sessions ADD CONSTRAINT network_sessions_mode_check CHECK (mode IN ('sni','route'));
