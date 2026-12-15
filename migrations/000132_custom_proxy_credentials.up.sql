ALTER TABLE proxy_credentials
    ADD COLUMN custom_username text,
    ADD COLUMN custom_password_hash text,
    ADD CONSTRAINT proxy_custom_pair CHECK (
        (custom_username IS NULL AND custom_password_hash IS NULL)
        OR (custom_username IS NOT NULL AND custom_password_hash IS NOT NULL AND entitlement_id IS NULL)
    );

CREATE UNIQUE INDEX proxy_active_custom_username_idx
    ON proxy_credentials (lower(custom_username COLLATE "C"))
    WHERE revoked_at IS NULL AND custom_username IS NOT NULL;
