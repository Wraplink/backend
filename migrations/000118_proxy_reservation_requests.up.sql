ALTER TABLE proxy_usage_reservations ADD COLUMN requested_bytes bigint;
UPDATE proxy_usage_reservations SET requested_bytes = reserved_bytes;
ALTER TABLE proxy_usage_reservations ALTER COLUMN requested_bytes SET NOT NULL;
ALTER TABLE proxy_usage_reservations ADD CHECK (requested_bytes >= reserved_bytes);
