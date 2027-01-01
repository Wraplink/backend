package dnsregistry

import (
 "context"
 "encoding/json"
 "fmt"
 "time"

 "github.com/jackc/pgx/v5"
)

// PollAllocations assigns pending leases to a registered agent.
// The caller must authenticate the agent identity before invoking this method.
func PollAllocations(ctx context.Context, db allocationTransactionDB, agentID string, sniAvailable, routeAvailable int, duration time.Duration) ([]json.RawMessage, error) {
 if agentID == "" || sniAvailable < 0 || routeAvailable < 0 || duration < time.Second {
  return nil, fmt.Errorf("invalid allocation poll")
 }
 leases := make([]json.RawMessage, 0)
 err := mutateAllocations(ctx, db, func(tx pgx.Tx, revision int64) error {
  var sniCapacity, routeCapacity int
  err := tx.QueryRow(ctx, `
  SELECT sni_capacity, route_capacity FROM network_agent_health
  WHERE id = $1 AND NOT proxy_disabled AND network_node_synced('edge',id) AND status = 'online' AND last_seen_at>now()-interval '2 minutes' FOR SHARE
  `, agentID).Scan(&sniCapacity, &routeCapacity)
  if err == pgx.ErrNoRows { return nil }
  if err != nil { return err }
  for _, item := range []struct{ kind string; available, capacity int }{
   {"sni", sniAvailable, sniCapacity}, {"route", routeAvailable, routeCapacity},
  } {
   var occupied int
   if err := tx.QueryRow(ctx, `
    SELECT count(*) FROM network_allocations
    WHERE agent_id = $1 AND type = $2 AND state IN ('assigned','active')
      AND expires_at > clock_timestamp()
   `, agentID, item.kind).Scan(&occupied); err != nil { return err }
   limit := min(item.available, item.capacity - occupied, 500)
   if limit <= 0 { continue }
   rows, err := tx.Query(ctx, `
    WITH candidates AS (
     SELECT a.id FROM network_allocations a
     WHERE a.state = 'pending' AND a.type = $2
      AND (a.agent_id IS NULL OR a.agent_id = $1)
      AND EXISTS (SELECT 1 FROM network_domain_policies d
       WHERE d.domain = a.domain 
       AND d.mode = CASE WHEN $2 = 'sni' THEN 'hijack' ELSE 'route' END)
     ORDER BY a.domain, a.id LIMIT $3
    ), assigned AS (
     UPDATE network_allocations a SET state = 'assigned', agent_id = $1,
      revision = $4, expires_at = clock_timestamp() + $5 * interval '1 second'
     FROM candidates c WHERE a.id = c.id RETURNING a.*
    )
    SELECT jsonb_strip_nulls(to_jsonb(a) || jsonb_build_object(
     'address', host(a.address), 'address_ipv6', host(a.address_ipv6),
     'destination_ip', host(a.destination_ip)))
    FROM assigned a ORDER BY a.domain, a.id
   `, agentID, item.kind, limit, revision, duration.Seconds())
   if err != nil { return err }
   for rows.Next() {
    var payload []byte
    if err := rows.Scan(&payload); err != nil { rows.Close(); return err }
    leases = append(leases, json.RawMessage(payload))
   }
   err = rows.Err()
   rows.Close()
   if err != nil { return err }
   if item.kind == "sni" && len(leases) < limit {
    replicas, err := assignSNIReplicas(ctx, tx, agentID, limit-len(leases), revision, duration)
    if err != nil { return err }
    leases = append(leases, replicas...)
   }
  }
  return nil
 })
 if err != nil { return nil, err }
 return leases, nil
}

func assignSNIReplicas(ctx context.Context, tx pgx.Tx, agentID string, limit int, revision int64, duration time.Duration) ([]json.RawMessage, error) {
 rows, err := tx.Query(ctx, `
 WITH candidates AS (
  SELECT DISTINCT d.domain FROM network_domain_policies d
  WHERE d.mode = 'hijack'
   AND EXISTS (SELECT 1 FROM network_allocations a WHERE a.domain = d.domain
    AND a.type = 'sni' AND a.state = 'active' AND a.expires_at > clock_timestamp())
   AND NOT EXISTS (SELECT 1 FROM network_allocations a WHERE a.domain = d.domain
    AND a.type = 'sni' AND a.agent_id = $1 AND a.state IN ('assigned','active'))
  ORDER BY d.domain LIMIT $2
 ), assigned AS (
  INSERT INTO network_allocations (id, domain, type, state, agent_id, revision, expires_at)
  SELECT gen_random_uuid(), domain, 'sni', 'assigned', $1, $3,
   clock_timestamp() + $4 * interval '1 second' FROM candidates
  ON CONFLICT DO NOTHING RETURNING *
 )
 SELECT jsonb_strip_nulls(to_jsonb(a)) FROM assigned a ORDER BY a.domain
 `, agentID, limit, revision, duration.Seconds())
 if err != nil { return nil, err }
 defer rows.Close()
 leases := make([]json.RawMessage, 0)
 for rows.Next() {
  var payload []byte
  if err := rows.Scan(&payload); err != nil { return nil, err }
  leases = append(leases, json.RawMessage(payload))
 }
 return leases, rows.Err()
}
