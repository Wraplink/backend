DROP TABLE contact_status_events;
DROP INDEX contact_actionable_idx;
ALTER TABLE contact_messages DROP COLUMN status_version, DROP COLUMN status;
