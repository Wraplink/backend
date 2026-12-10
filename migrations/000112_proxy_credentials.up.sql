CREATE TABLE proxy_credentials (
 id uuid PRIMARY KEY,
 user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 secret_hash bytea NOT NULL CHECK (octet_length(secret_hash)=32),
 created_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz
);
CREATE INDEX proxy_credentials_user_idx ON proxy_credentials(user_id);
CREATE UNIQUE INDEX proxy_credentials_active_user_idx ON proxy_credentials(user_id) WHERE revoked_at IS NULL;
