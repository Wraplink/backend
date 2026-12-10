ALTER TABLE proxy_usage_reservations
    ADD COLUMN route_allocation_id uuid,
    ADD COLUMN route_allocation_generation bigint,
    ADD CONSTRAINT proxy_usage_route_binding_check CHECK (
        (route_allocation_id IS NULL AND route_allocation_generation IS NULL AND node_id NOT LIKE 'route:%')
        OR (route_allocation_id IS NOT NULL AND route_allocation_generation IS NOT NULL
            AND route_allocation_generation >= 0 AND edge_entitlement_id IS NOT NULL
            AND node_id LIKE 'route:%')
    );
