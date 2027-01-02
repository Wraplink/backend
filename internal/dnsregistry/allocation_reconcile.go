package dnsregistry

import (
 "context"

 "github.com/jackc/pgx/v5"
)

// ReconcileAllocations preserves valid leases and removes obsolete ones.
// Route inventory owns the public address and generation; this repository
// never selects a new route address.
func ReconcileAllocations(ctx context.Context, db allocationTransactionDB) error {
 return mutateAllocations(ctx, db, func(tx pgx.Tx, revision int64) error {
  _, err := tx.Exec(ctx, `
  DELETE FROM network_allocations a
  WHERE NOT EXISTS (
   SELECT 1 FROM network_domain_policies d
   WHERE d.domain = a.domain
   AND ((d.mode = 'hijack' AND a.type = 'sni')
    OR (d.mode = 'route' AND a.type = 'route' AND EXISTS (
     SELECT 1 FROM network_route_assignments r
     JOIN network_route_agent_ips i ON i.id = r.agent_ip_id
     WHERE r.domain = d.domain AND i.enabled AND r.state <> 'releasing'
      AND r.generation = a.generation AND i.agent_id = a.agent_id
      AND i.public_ip = a.address AND r.destination_ip = a.destination_ip
      AND r.protocol = a.protocol
      AND COALESCE(r.destination_port_start, 0) = a.destination_port_start
      AND COALESCE(r.destination_port_end, 0) = a.destination_port_end
    )))
  ) OR a.state = 'failed'
    OR (a.state IN ('assigned', 'active') AND a.expires_at <= clock_timestamp())
  `)
  if err != nil { return err }
  _, err = tx.Exec(ctx, `
  INSERT INTO network_allocations (id, domain, type, state, revision)
  SELECT gen_random_uuid(), d.domain, 'sni', 'pending', $1
  FROM network_domain_policies d
  WHERE d.mode = 'hijack'
    AND NOT EXISTS (SELECT 1 FROM network_allocations a WHERE a.domain = d.domain AND a.type = 'sni')
  ON CONFLICT DO NOTHING
  `, revision)
  if err != nil { return err }
  _, err = tx.Exec(ctx, `
  INSERT INTO network_allocations
   (id, domain, type, state, agent_id, address, generation, destination_ip,
    protocol, destination_port_start, destination_port_end, revision)
  SELECT gen_random_uuid(), d.domain, 'route', 'pending', i.agent_id, i.public_ip,
    r.generation, r.destination_ip, r.protocol, COALESCE(r.destination_port_start, 0),
    COALESCE(r.destination_port_end, 0), $1
  FROM network_domain_policies d
  JOIN network_route_assignments r ON r.domain = d.domain
  JOIN network_route_agent_ips i ON i.id = r.agent_ip_id
  WHERE d.mode = 'route' AND i.enabled AND EXISTS (SELECT FROM network_agent_health h WHERE h.id=i.agent_id AND NOT h.proxy_disabled AND network_node_synced('edge',h.id) AND h.status='online' AND h.last_seen_at>now()-interval '2 minutes') AND r.state <> 'releasing'
    AND NOT EXISTS (SELECT 1 FROM network_allocations a WHERE a.domain = d.domain AND a.type = 'route')
  ON CONFLICT DO NOTHING
  `, revision)
  return err
 })
}
