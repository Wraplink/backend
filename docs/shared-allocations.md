# Backend shared allocation authority

Optional mode, disabled by default. Apply migration 000104_shared_allocations. The backend persists leases and a monotonic revision in network_allocations and network_allocation_revision. Existing route inventory and generation remain authoritative.

## Configuration

Set WRAPLINK_SHARED_ALLOCATIONS_ENABLED=true only during coordinated migration. DNS controllers require the matching network control key, registration and backend agent snapshots. Edge agents require HTTPS, existing health registration and individual WRAPLINK_SESSION_AGENT_TOKEN credentials.

## API

All paths below are under /api/v1/internal/network/allocations.

| Method | Path | Authentication | Request / response |
| --- | --- | --- | --- |
| GET | /snapshot | X-Network-Control-Key | revision, generated_at, leases |
| POST | /poll | X-Network-Agent-ID and bearer token | sni_available, route_available / leases |
| POST | /report | Agent ID and bearer token | lease_id, success, address, address_ipv6, sni, route_id, generation / ok |
| POST | /heartbeat | Agent ID and bearer token | lease_ids / release_lease_ids |

The worker reconciles every five seconds; lease duration is 30 seconds. DNS consumers fetch every five seconds and cap validity at 15 seconds from snapshot generation. Empty snapshots withdraw leases. Client entitlement enforcement remains separate.

## Operations

Inspect allocation state without modifying rows:

```sql
SELECT domain, type, state, agent_id, address, generation, expires_at
FROM network_allocations ORDER BY domain, agent_id;
SELECT revision FROM network_allocation_revision;
```

Check agent health and route inventory before investigating missing leases. Do not manually activate allocations or bypass generation fencing.

See [platform migration and rollback](https://github.com/Wraplink/platform/blob/main/docs/shared-allocations-migration.md). PostgreSQL lifecycle tests passed; live distributed and kernel dataplane validation remain release gates.
