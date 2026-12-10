ALTER TABLE proxy_usage_reservations
    ALTER COLUMN credential_id DROP NOT NULL,
    ADD COLUMN edge_entitlement_id uuid,
    ADD CONSTRAINT usage_reservation_origin CHECK (
        (credential_id IS NOT NULL AND edge_entitlement_id IS NULL)
        OR (credential_id IS NULL AND edge_entitlement_id IS NOT NULL AND tunnel_id IS NULL)
    );
