-- Restore IPv4 checks once IPv6 rows have been removed or reassigned.
ALTER TABLE network_route_assignments DROP CONSTRAINT network_route_assignments_destination_ip_check,
    ADD CONSTRAINT network_route_assignments_destination_ip_check CHECK (family(destination_ip) = 4);
ALTER TABLE network_route_agent_ips DROP CONSTRAINT network_route_agent_ips_public_ip_check,
    ADD CONSTRAINT network_route_agent_ips_public_ip_check CHECK (family(public_ip) = 4);
ALTER TABLE network_ip_approvals DROP CONSTRAINT network_ip_approvals_client_ip_check,
    ADD CONSTRAINT network_ip_approvals_client_ip_check CHECK (family(client_ip) = 4 AND masklen(client_ip) = 32);
ALTER TABLE network_saved_ips DROP CONSTRAINT network_saved_ips_client_ip_check,
    ADD CONSTRAINT network_saved_ips_client_ip_check CHECK (family(client_ip) = 4 AND masklen(client_ip) = 32);
