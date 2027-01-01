package dnsregistry

import (
 "context"
 "fmt"

 "github.com/jackc/pgx/v5"
)

type allocationTransactionDB interface {
 Begin(context.Context) (pgx.Tx, error)
}

// mutateAllocations serializes lifecycle writers on the singleton revision
// row. The callback must use the supplied revision for all changed leases.
// Returning an error rolls back both the lease changes and revision.
func mutateAllocations(ctx context.Context, db allocationTransactionDB, mutate func(pgx.Tx, int64) error) error {
 tx, err := db.Begin(ctx)
 if err != nil {
  return fmt.Errorf("begin allocation mutation: %w", err)
 }
 defer tx.Rollback(context.Background())

 var revision int64
 err = tx.QueryRow(ctx, `
 UPDATE network_allocation_revision
 SET revision = revision + 1
 WHERE singleton
 RETURNING revision
 `).Scan(&revision)
 if err != nil {
  return fmt.Errorf("advance allocation revision: %w", err)
 }
 if err := mutate(tx, revision); err != nil {
  return err
 }
 // Keep route assignment status in the same transaction as lease changes.
 if _, err := tx.Exec(ctx, `
 UPDATE network_route_assignments r SET state = CASE WHEN EXISTS (
  SELECT 1 FROM network_allocations a
  JOIN network_route_agent_ips i ON i.id = r.agent_ip_id
  JOIN network_agent_health h ON h.id = i.agent_id
  JOIN network_domain_policies d ON d.domain = r.domain
  WHERE a.domain = r.domain AND a.type = 'route' AND a.state = 'active'
   AND a.expires_at > clock_timestamp() AND a.generation = r.generation
   AND a.agent_id = i.agent_id AND a.address = i.public_ip
   AND a.destination_ip = r.destination_ip AND a.protocol = r.protocol
   AND a.destination_port_start = COALESCE(r.destination_port_start,0)
   AND a.destination_port_end = COALESCE(r.destination_port_end,0)
   AND d.mode = 'route' AND i.enabled
   AND i.last_seen_at > now() - interval '2 minutes'
   AND NOT h.proxy_disabled AND network_node_synced('edge',h.id) AND h.status = 'online' AND h.last_seen_at > now() - interval '2 minutes'
 ) THEN 'active' ELSE 'pending' END, updated_at = now()
 WHERE r.state IN ('active','provisioning','pending')
 AND (r.state = 'active' OR EXISTS (
  SELECT 1 FROM network_allocations a WHERE a.domain=r.domain AND a.type='route' AND a.state='active'
 ))
 `); err != nil { return fmt.Errorf("synchronize route assignment status: %w",err) }
 if err := tx.Commit(ctx); err != nil {
  return fmt.Errorf("commit allocation mutation: %w", err)
 }
 return nil
}

// ExpireAllocations removes expired replicas and assignments. Policy
// reconciliation must recreate any still-required pending allocations.
func ExpireAllocations(ctx context.Context, db allocationTransactionDB) error {
 return mutateAllocations(ctx, db, func(tx pgx.Tx, revision int64) error {
  _, err := tx.Exec(ctx, `
 DELETE FROM network_allocations
 WHERE state IN ('assigned', 'active') AND expires_at <= clock_timestamp()
 `)
  return err
 })
}
