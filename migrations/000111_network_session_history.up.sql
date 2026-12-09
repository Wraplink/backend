ALTER TABLE network_disconnect_commands ADD COLUMN requested_by_owner boolean NOT NULL DEFAULT false;

CREATE TABLE network_session_observations (
    observed_at timestamptz PRIMARY KEY
);

CREATE TABLE network_session_observation_counts (
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    observed_at timestamptz NOT NULL REFERENCES network_session_observations(observed_at) ON DELETE CASCADE,
    online_sessions bigint NOT NULL CHECK (online_sessions > 0),
    PRIMARY KEY (user_id, observed_at)
);

CREATE INDEX network_session_observation_counts_observed_at_idx
    ON network_session_observation_counts(observed_at);
