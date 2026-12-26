DROP TRIGGER track_edge_recovery ON network_agent_health;
DROP FUNCTION track_edge_recovery();
ALTER TABLE network_agent_health DROP COLUMN edge_heartbeats;
DROP TRIGGER release_edge_affinity ON network_entitlements;
DROP FUNCTION release_edge_affinity();
DROP TABLE network_edge_affinity, network_edge_settings_audit;
ALTER TABLE network_domain_policy_revision DROP COLUMN edge_settings;
DROP SEQUENCE network_edge_rotation;
