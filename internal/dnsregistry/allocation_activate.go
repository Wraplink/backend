package dnsregistry

import (
 "context"
 "fmt"
 "net/netip"
 "time"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)

type AllocationActivation struct {
 LeaseID string
 AgentID string
 Address string
 AddressIPv6 string
 SNI string
 RouteID string
 Generation int64
}

func ActivateAllocation(ctx context.Context, db allocationTransactionDB, a AllocationActivation, duration time.Duration) error {
 id, err := uuid.Parse(a.LeaseID)
 ip, ipErr := netip.ParseAddr(a.Address)
 if err != nil || ipErr != nil || ip.Zone() != "" || a.AgentID == "" || duration < time.Second {
  return fmt.Errorf("invalid activation")
 }
 var ipv6 any
 if a.AddressIPv6 != "" {
  v6, err := netip.ParseAddr(a.AddressIPv6)
  if err != nil || !v6.Is6() || v6.Is4In6() || v6.Zone() != "" {
   return fmt.Errorf("invalid IPv6 activation address")
  }
  ipv6 = v6.String()
 }
 return mutateAllocations(ctx, db, func(tx pgx.Tx, revision int64) error {
  tag, err := tx.Exec(ctx, `
   UPDATE network_allocations a SET state = 'active',
    address = $4::inet, address_ipv6 = $5::inet, sni = NULLIF($6,''),
    route_id = NULLIF($7,''), revision = $8,
    expires_at = clock_timestamp() + $9 * interval '1 second'
   WHERE NOT EXISTS (SELECT FROM network_agent_health h WHERE h.id=a.agent_id AND h.proxy_disabled) AND a.id = $1 AND a.agent_id = $2 AND a.generation = $3
    AND a.state = 'assigned' AND a.expires_at > clock_timestamp()
    AND EXISTS (SELECT 1 FROM network_domain_policies d
     WHERE d.domain = a.domain 
     AND ((a.type = 'sni' AND d.mode = 'hijack'
      AND NOT EXISTS (SELECT 1 FROM network_route_agent_ips i
       WHERE i.enabled AND (i.public_ip = $4::inet OR i.public_ip = $5::inet)))
     OR (a.type = 'route' AND d.mode = 'route' AND a.address = $4::inet
      AND $5::inet IS NULL AND EXISTS (
       SELECT 1 FROM network_route_assignments r
       JOIN network_route_agent_ips i ON i.id = r.agent_ip_id
       WHERE r.domain = a.domain AND r.generation = a.generation
        AND i.enabled AND i.agent_id = a.agent_id AND i.public_ip = a.address
        AND r.state <> 'releasing' AND r.destination_ip = a.destination_ip
        AND r.protocol = a.protocol
        AND COALESCE(r.destination_port_start,0) = a.destination_port_start
        AND COALESCE(r.destination_port_end,0) = a.destination_port_end
      ))))
  `, id.String(), a.AgentID, a.Generation, ip.String(), ipv6, a.SNI, a.RouteID, revision, duration.Seconds())
  if err != nil { return err }
  if tag.RowsAffected() != 1 { return fmt.Errorf("allocation activation rejected: stale lease or policy") }
  return nil
 })
}
