ALTER TABLE proxy_usage_reservations DROP CONSTRAINT proxy_usage_reservations_check;
ALTER TABLE proxy_usage_reservations ADD CONSTRAINT proxy_usage_reservations_check CHECK (
    (unlimited AND route_allocation_id IS NOT NULL)
    OR (upload_bytes <= reserved_bytes AND download_bytes <= reserved_bytes - upload_bytes)
);
