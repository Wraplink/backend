CREATE TABLE network_agent_forwarding_health (
  agent_ip_id uuid NOT NULL REFERENCES network_route_agent_ips(id) ON DELETE CASCADE,
  agent_id text NOT NULL REFERENCES network_agent_health(id) ON DELETE CASCADE,
  protocol text NOT NULL CHECK (protocol IN ('tcp', 'udp')),
  status text NOT NULL CHECK (status IN ('unverified', 'healthy', 'degraded', 'unhealthy')),
  latency_ms double precision CHECK (latency_ms >= 0 AND latency_ms < 60000),
  consecutive_failures integer NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
  consecutive_successes integer NOT NULL DEFAULT 0 CHECK (consecutive_successes >= 0),
  last_checked_at timestamptz NOT NULL,
  last_success_at timestamptz,
  failure_reason text NOT NULL DEFAULT '' CHECK (length(failure_reason) <= 512),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (agent_ip_id, agent_id, protocol)
);
CREATE INDEX network_agent_forwarding_health_agent_idx ON network_agent_forwarding_health(agent_id);
