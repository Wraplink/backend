package dnsregistry

import (
 "context"
 "encoding/json"
 "fmt"
 "time"

 "github.com/jackc/pgx/v5"
)

type AllocationSnapshot struct {
 Revision uint64 `json:"revision"`
 GeneratedAt time.Time `json:"generated_at"`
 Leases []json.RawMessage `json:"leases"`
}

type allocationSnapshotDB interface {
 QueryRow(context.Context, string, ...any) pgx.Row
}

// ReadAllocationSnapshot uses a single PostgreSQL statement so revision,
// lease contents and expiry cutoff share the same MVCC snapshot.
func ReadAllocationSnapshot(ctx context.Context, db allocationSnapshotDB) (AllocationSnapshot, error) {
 var result AllocationSnapshot
 var payload []byte
 err := db.QueryRow(ctx, `
 SELECT r.revision, statement_timestamp(),
 COALESCE((
  SELECT jsonb_agg(jsonb_strip_nulls(to_jsonb(a) ||
   jsonb_build_object('address', host(a.address),
    'address_ipv6', host(a.address_ipv6),
    'destination_ip', host(a.destination_ip))) ORDER BY a.domain, a.agent_id, a.id)
  FROM network_allocations a
  WHERE NOT EXISTS(SELECT FROM network_agent_health h WHERE h.id=a.agent_id AND h.proxy_disabled) AND a.state = 'active' AND a.expires_at > statement_timestamp()
 ), '[]'::jsonb)
 FROM network_allocation_revision r WHERE r.singleton
 `).Scan(&result.Revision, &result.GeneratedAt, &payload)
 if err != nil {
  return AllocationSnapshot{}, fmt.Errorf("read allocation snapshot: %w", err)
 }
 if err := json.Unmarshal(payload, &result.Leases); err != nil {
  return AllocationSnapshot{}, fmt.Errorf("decode allocation snapshot: %w", err)
 }
 result.GeneratedAt = result.GeneratedAt.UTC()
 return result, nil
}
