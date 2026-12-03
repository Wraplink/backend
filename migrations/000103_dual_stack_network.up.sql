ALTER TABLE network_saved_ips DROP CONSTRAINT network_saved_ips_client_ip_check,
    ADD CONSTRAINT network_saved_ips_client_ip_check CHECK (masklen(client_ip) = CASE family(client_ip) WHEN 4 THEN 32 ELSE 128 END);
ALTER TABLE network_ip_approvals DROP CONSTRAINT network_ip_approvals_client_ip_check,
    ADD CONSTRAINT network_ip_approvals_client_ip_check CHECK (masklen(client_ip) = CASE family(client_ip) WHEN 4 THEN 32 ELSE 128 END);
ALTER TABLE network_route_agent_ips DROP CONSTRAINT network_route_agent_ips_public_ip_check,
    ADD CONSTRAINT network_route_agent_ips_public_ip_check CHECK (masklen(public_ip) = CASE family(public_ip) WHEN 4 THEN 32 ELSE 128 END);
ALTER TABLE network_route_assignments DROP CONSTRAINT network_route_assignments_destination_ip_check,
    ADD CONSTRAINT network_route_assignments_destination_ip_check CHECK (masklen(destination_ip) = CASE family(destination_ip) WHEN 4 THEN 32 ELSE 128 END);
