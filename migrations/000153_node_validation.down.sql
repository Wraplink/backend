-- The original disabled flags and acknowledgements remain authoritative.
CREATE TABLE IF NOT EXISTS network_validation_archive AS SELECT * FROM network_validation_events WITH NO DATA;
INSERT INTO network_validation_archive SELECT * FROM network_validation_events;
DROP TABLE network_validation_events;
ALTER TABLE network_dns_admin DROP COLUMN validation;
ALTER TABLE network_agent_health DROP COLUMN validation;
