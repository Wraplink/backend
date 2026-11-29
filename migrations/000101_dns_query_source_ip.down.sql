DROP INDEX idx_dns_query_events_source_ip_time;
ALTER TABLE dns_query_events DROP COLUMN source_ip;
