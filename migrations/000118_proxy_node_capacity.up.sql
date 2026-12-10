ALTER TABLE network_agent_health ADD COLUMN proxy_capacity integer
 CHECK (proxy_capacity BETWEEN 1 AND 1000000);
