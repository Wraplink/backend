# Connection session management

The routes below use the same authenticated account scope as
`GET /api/v1/me/network/session-status` and
`GET /api/v1/me/network/session-stream`. Responses use `Cache-Control: no-store`.

| Method and path (under `/api/v1/me/network`) | Response |
| --- | --- |
| `GET /session-history?range=24h` | `{points, peak, average, bucketSeconds}` |
| `GET /sessions` | `{items, truncated}`, newest sessions first, up to 100 |
| `POST /sessions/{sessionID}/disconnect` | HTTP 202 and `{commandId, status}` |
| `GET /disconnect-commands/{commandID}` | `{commandId, status}` |

## History

The default range is `24h`. Supported ranges are `24h` (5-minute buckets),
`7d` (1-hour buckets), and `30d` (4-hour buckets). Other values return HTTP 400.
The bucket timestamps `at` are UTC. Each point includes the number of
`observations` and `count`, the maximum concurrent session count observed in that
bucket. A zero count means observations completed and none saw an active
session. A null count means that no observations completed. Overall peak and
average are computed from successful observations, including observed zeroes.
Both are null when there are no observations.

The API process records an observation every 30 seconds. Multiple replicas
share one atomic record per UTC slot. Live status, the session list and history
use the same active entitlement and subscription checks and a 45-second
heartbeat window. History starts when the upgraded API first records a
successful observation. Existing rows store only the latest heartbeat and
cannot reconstruct past presence. Service outages can leave gaps, and partially
observed buckets only describe their successful observations. Sessions and
peaks between observations can be missed. Observations are retained for 31 days.

## Individual disconnect

Items include `id`, `agentId`, `region` when reported, `protocol`, `clientIp`,
`connectedAt`, `lastHeartbeat`, `status`, reported `uploadBytes` and
`downloadBytes`, `canDisconnect`, and the account's `pendingCommandId` when
present. All timestamps are UTC. `truncated` indicates more active sessions than
the list limit.

Send a fresh nonzero UUID in the `Idempotency-Key` header for each new request.
Retry the same request with the same key to retrieve its original command.
Missing or malformed IDs or keys return HTTP 400. A session or command from
another account returns HTTP 404. Unsupported or inactive sessions, another
pending command for the same session, or reusing a key for another target
returns HTTP 409.

The existing edge-agent command flow supports targeted disconnect for SNI/TCP
sessions. Other modes remain visible with `canDisconnect: false`. Commands move
from `pending` to `succeeded`, `failed`, or `expired`. Pending commands expire
after two minutes. Success requires acknowledgement from the assigned agent
and only changes the selected session. The existing command table records the
actor, target, request origin and acknowledgement for auditing. Owner commands
do not modify the entitlement or the administrative disconnect timestamp.

## Deployment

1. Apply migration 111 with the normal PostgreSQL migration runner before starting
   the new API. It adds the observation tables and the command origin field.
2. Roll out the backend across all API replicas before deploying the frontend.
   That order ensures older API replicas cannot classify owner commands as
   administrative disconnects during a rolling deploy.
3. Deploy the frontend as usual. The existing SSE route and proxy configuration
   continue to carry the live counter. No new environment variables are required.

For rollback, roll back the frontend first, then the backend. Keep migration 111
when preserving recorded history. Reverting the migration drops the observation
tables and removes the owner-command origin field. Existing commands will then
lose their origin and older APIs may classify historical owner disconnects as
administrative.
