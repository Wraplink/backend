CREATE TABLE network_gaming_probe_health (
    kind text NOT NULL CHECK (kind IN ('gaming_dns', 'developer_dns', 'origin_dns', 'sni')),
    target_ip inet NOT NULL,
    domain text NOT NULL CHECK (length(domain) BETWEEN 1 AND 253),
    agent_id text NOT NULL DEFAULT '',
    status text NOT NULL CHECK (status IN ('unverified', 'healthy', 'degraded', 'unhealthy')),
    latency_ms double precision CHECK (latency_ms >= 0 AND latency_ms < 60000),
    consecutive_failures integer NOT NULL DEFAULT 0 CHECK (consecutive_failures BETWEEN 0 AND 3),
    consecutive_successes integer NOT NULL DEFAULT 0 CHECK (consecutive_successes BETWEEN 0 AND 2),
    last_checked_at timestamptz NOT NULL,
    last_success_at timestamptz,
    failure_reason text NOT NULL DEFAULT '' CHECK (length(failure_reason) <= 512),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind IN ('gaming_dns', 'developer_dns') AND agent_id = '') OR (kind IN ('origin_dns', 'sni') AND agent_id <> '')),
    PRIMARY KEY (kind, target_ip, domain, agent_id)
);
CREATE INDEX network_gaming_probe_health_agent_idx ON network_gaming_probe_health(agent_id) WHERE kind IN ('origin_dns', 'sni');
