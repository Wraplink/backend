package dnsregistry

import (
 "context"
 "fmt"
 "time"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

// RenewAllocations renews only live leases owned by the authenticated agent.
// Unknown, expired and revoked leases are returned for dataplane removal.
func RenewAllocations(ctx context.Context, db allocationTransactionDB, agentID string, ids []string, duration time.Duration) ([]string, error) {
 if agentID == "" || duration < time.Second || len(ids) > 20000 {
  return nil, fmt.Errorf("invalid allocation heartbeat")
 }
 release := make([]string, 0)
 err := mutateAllocations(ctx, db, func(tx pgx.Tx, revision int64) error {
  for _, id := range ids {
   parsed, err := uuid.Parse(id)
   if err != nil { release = append(release, id); continue }
   tag, err := tx.Exec(ctx, `
    UPDATE network_allocations a
    SET expires_at = clock_timestamp() + $3 * interval '1 second', revision = $4
    WHERE NOT EXISTS (SELECT FROM network_agent_health h WHERE h.id=a.agent_id AND h.proxy_disabled) AND a.id = $1 AND a.agent_id = $2 AND a.state = 'active'
     AND a.expires_at > clock_timestamp()
     AND EXISTS (SELECT 1 FROM network_domain_policies d WHERE d.domain = a.domain 
      AND ((a.type = 'sni' AND d.mode = 'hijack')
       OR (a.type = 'route' AND d.mode = 'route' AND EXISTS (
        SELECT 1 FROM network_route_assignments r JOIN network_route_agent_ips i ON i.id = r.agent_ip_id
        WHERE r.domain = a.domain AND r.generation = a.generation
         AND i.agent_id = a.agent_id AND i.public_ip = a.address AND i.enabled
         AND r.state <> 'releasing'
         AND r.destination_ip = a.destination_ip AND r.protocol = a.protocol
         AND COALESCE(r.destination_port_start, 0) = a.destination_port_start
         AND COALESCE(r.destination_port_end, 0) = a.destination_port_end
       ))))
   `, parsed.String(), agentID, duration.Seconds(), revision)
   if err != nil { return err }
   if tag.RowsAffected() == 0 { release = append(release, id) }
  }
  return nil
 })
 if err != nil { return nil, err }
 return release, nil
}

// FailAllocation fences failure reports by ownership and route generation.
func FailAllocation(ctx context.Context, db allocationTransactionDB, agentID, id string, generation int64) error {
 parsed, err := uuid.Parse(id)
 if err != nil || agentID == "" { return fmt.Errorf("invalid allocation failure report") }
 return mutateAllocations(ctx, db, func(tx pgx.Tx, revision int64) error {
  tag, err := tx.Exec(ctx, `
   UPDATE network_allocations SET state = 'failed', revision = $4
   WHERE id = $1 AND agent_id = $2 AND generation = $3
    AND state IN ('assigned', 'active') AND expires_at > clock_timestamp()
  `, parsed.String(), agentID, generation, revision)
  if err != nil { return err }
  if tag.RowsAffected() == 0 { return fmt.Errorf("allocation no longer owned or valid") }
  return nil
 })
}
