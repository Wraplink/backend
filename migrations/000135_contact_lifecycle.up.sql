ALTER TABLE contact_messages
 ADD COLUMN status text NOT NULL DEFAULT 'new' CHECK (status IN ('new','in_progress','answered','closed')),
 ADD COLUMN status_version integer NOT NULL DEFAULT 0 CHECK (status_version >= 0);
CREATE INDEX contact_actionable_idx ON contact_messages(created_at,id)
 WHERE status IN ('new','in_progress');

-- Retain the authenticated actor's identity even if their account is later removed.
CREATE TABLE contact_status_events (
 message_id uuid NOT NULL REFERENCES contact_messages(id),
 version integer NOT NULL CHECK (version > 0),
 previous_status text NOT NULL,
 status text NOT NULL CHECK (status IN ('new','in_progress','answered','closed')),
 actor_id uuid NOT NULL,
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(message_id,version),
 CHECK (previous_status <> status)
);
