ALTER TABLE dns_query_events ADD COLUMN source_ip inet;

CREATE INDEX idx_dns_query_events_source_ip_time
    ON dns_query_events (source_ip, observed_at DESC)
    WHERE source_ip IS NOT NULL;
