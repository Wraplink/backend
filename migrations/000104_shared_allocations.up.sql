CREATE TABLE network_allocation_revision (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0)
);
INSERT INTO network_allocation_revision (singleton) VALUES (true);

CREATE TABLE network_allocations (
    id uuid PRIMARY KEY,
    domain text NOT NULL CHECK (domain <> ''),
    type text NOT NULL CHECK (type IN ('sni', 'route')),
    state text NOT NULL CHECK (state IN ('pending', 'assigned', 'active', 'failed')),
    agent_id text,
    address inet,
    address_ipv6 inet CHECK (family(address_ipv6) = 6),
    sni text,
    route_id text,
    generation bigint NOT NULL DEFAULT 0 CHECK (generation >= 0),
    destination_ip inet,
    protocol text,
    destination_port_start integer NOT NULL DEFAULT 0 CHECK (destination_port_start BETWEEN 0 AND 65535),
    destination_port_end integer NOT NULL DEFAULT 0 CHECK (destination_port_end BETWEEN 0 AND 65535),
    revision bigint NOT NULL CHECK (revision >= 0),
    expires_at timestamptz,
    CHECK (state NOT IN ('assigned', 'active') OR (agent_id IS NOT NULL AND agent_id <> '' AND expires_at IS NOT NULL)),
    CHECK (state <> 'active' OR address IS NOT NULL),
    CHECK (destination_port_start <= destination_port_end)
);
CREATE UNIQUE INDEX network_allocations_agent_domain_unique
    ON network_allocations (domain, type, agent_id)
    WHERE agent_id IS NOT NULL AND state IN ('assigned', 'active');
CREATE UNIQUE INDEX network_allocations_pending_unique
    ON network_allocations (domain, type) WHERE state = 'pending';
CREATE UNIQUE INDEX network_allocations_route_live_unique
    ON network_allocations (domain) WHERE type = 'route' AND state IN ('assigned', 'active');
CREATE INDEX network_allocations_active_expiry_idx
    ON network_allocations (expires_at) WHERE state = 'active';
