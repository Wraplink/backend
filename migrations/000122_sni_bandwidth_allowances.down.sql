-- Refuse rollback while SNI accounting records still depend on this schema.
ALTER TABLE proxy_usage_reservations ALTER COLUMN credential_id SET NOT NULL;
ALTER TABLE proxy_usage_reservations DROP CONSTRAINT usage_reservation_origin, DROP COLUMN edge_entitlement_id;
