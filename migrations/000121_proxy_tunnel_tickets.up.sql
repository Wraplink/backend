CREATE TABLE proxy_tunnel_tickets (
    tunnel_id uuid PRIMARY KEY,
    node_id text NOT NULL,
    credential_id uuid NOT NULL REFERENCES proxy_credentials(id) ON DELETE CASCADE,
    subscription_id uuid NOT NULL REFERENCES user_subscriptions(id) ON DELETE CASCADE,
    secret_hash bytea NOT NULL CHECK (octet_length(secret_hash) = 32),
    expires_at timestamptz NOT NULL
);
CREATE INDEX proxy_tunnel_tickets_expiry ON proxy_tunnel_tickets(expires_at);
ALTER TABLE proxy_usage_reservations ADD COLUMN tunnel_id uuid;
