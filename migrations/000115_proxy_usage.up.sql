CREATE TABLE proxy_usage_reservations (
 id uuid PRIMARY KEY,
 node_id text NOT NULL,
 credential_id uuid NOT NULL REFERENCES proxy_credentials(id) ON DELETE CASCADE,
 subscription_id uuid NOT NULL REFERENCES user_subscriptions(id) ON DELETE CASCADE,
 unlimited boolean NOT NULL DEFAULT false,
 reserved_bytes bigint NOT NULL CHECK (reserved_bytes > 0),
 upload_bytes bigint NOT NULL DEFAULT 0 CHECK (upload_bytes >= 0),
 download_bytes bigint NOT NULL DEFAULT 0 CHECK (download_bytes >= 0),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 settled_at timestamptz,
 CHECK (upload_bytes <= reserved_bytes AND download_bytes <= reserved_bytes - upload_bytes)
);
CREATE INDEX proxy_usage_subscription_idx ON proxy_usage_reservations(subscription_id) WHERE settled_at IS NULL;
