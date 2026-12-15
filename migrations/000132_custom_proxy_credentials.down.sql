UPDATE proxy_credentials SET revoked_at = now()
    WHERE custom_username IS NOT NULL AND revoked_at IS NULL;
DROP INDEX proxy_active_custom_username_idx;
ALTER TABLE proxy_credentials DROP CONSTRAINT proxy_custom_pair,
    DROP COLUMN custom_username, DROP COLUMN custom_password_hash;
