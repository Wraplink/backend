CREATE TABLE content_snapshots (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source text NOT NULL,
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    domain_count integer NOT NULL CHECK (domain_count BETWEEN 1 AND 1000000),
    artifact bytea NOT NULL CHECK (octet_length(artifact) BETWEEN 1 AND 67108864),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE content_protection (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    generation bigint NOT NULL DEFAULT 1,
    settings jsonb NOT NULL DEFAULT '{"enabled":false,"modes":{}}',
    source text NOT NULL DEFAULT '',
    interval_minutes integer NOT NULL DEFAULT 360 CHECK(interval_minutes BETWEEN 60 AND 10080),
    active_id bigint REFERENCES content_snapshots(id),
    etag text NOT NULL DEFAULT '',
    modified text NOT NULL DEFAULT '',
    checked_at timestamptz,
    next_check timestamptz NOT NULL DEFAULT now(),
    failure text NOT NULL DEFAULT ''
);
INSERT INTO content_protection DEFAULT VALUES;
CREATE TABLE content_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor uuid,
    action text NOT NULL,
    generation bigint NOT NULL,
    details jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE content_node_status (
    kind text NOT NULL CHECK (kind IN ('dns','proxy','agent')),
    node_id text NOT NULL CHECK (length(node_id) BETWEEN 1 AND 128),
    generation bigint NOT NULL,
    digest text NOT NULL,
    blocked bigint NOT NULL CHECK (blocked >= 0),
    mapped bigint NOT NULL CHECK (mapped >= 0),
    ready boolean NOT NULL,
    seen_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (kind,node_id)
);
