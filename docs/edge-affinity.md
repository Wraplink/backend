# Session edge selection

Migration 149 extends network_domain_policy_revision with edge_settings. Finance through 147 is now on main at b8df5e0. Factory Reset (139) uses an explicit allowlist and leaves affinity untouched. The reviewed Finance snapshot (Backend #159, a6f48bd) combines the catalog and pricing in 140 and ends at 147. Its dependent #161 (df8a712) adds 148. Keep payment features disabled. Never renumber an applied migration.

Run `bash scripts/check-edge-release.sh` on the **combined release checkout** before migration. This compares the complete SQL inventory and SHA-256 digests, including historical files, against the reviewed set. It deliberately fails on an affinity-only checkout. Review any mismatch against the approved release and deployed artifact. The database version alone cannot verify file contents. Never regenerate this manifest to bypass a mismatch.

Either source integration order yields the same migration set for the verified combined snapshots. Deploy in ascending order through 139, 140–147, 148, 149, 150 and 151. A version-based runner skips missing lower versions after advancing. Stop if any are missing, the ledger is dirty, 139 was used for finance, or an earlier 149 installation lacks the finance schema. Such installations need a separate forward repair reviewed against their actual schema. See the Platform edge-affinity guide for coordinated rollout.

## Route revision hotfix (151)

On a verified clean 150 baseline, only 151 is pending. Do not replay 150. Rehearse on an isolated restore before rollout approval. The migration replaces the route assignment trigger under a five-second lock timeout. Empty statements and timestamp-only refreshes preserve the revision. Actual inserts, deletes and changes to routing fields invalidate controller snapshots. Entitlements, credentials, affinity bindings and activation flags are untouched.

The selector continues to require exact policy revision equality. An authenticated probe producing HTTP 503 now logs a bounded reason code such as `stale_policy_revision`, `ineligible_grant` or `no_eligible_agent`. Compare a fresh Developer probe with real A and AAAA queries on both controllers. Probes never create a binding. Verify that a genuine policy edit still invalidates older snapshots in the lab. Application rollback can retain 151. Reverting the trigger restores the original churn and requires separate database approval.

## Authority and identity

Activation in internal/networkentitlement/repository.go creates network_entitlements.id. The active IP uniqueness constraint and the DNS entitlement store reject ambiguity. Session selection uses the grant ID and mode. An agent-confirmed network_sessions row arrives after forwarding and cannot identify the first DNS request. Manual termination, inactivity handling and quota checks stay in their existing owners. Revocation triggers removal of the entitlement's network_edge_affinity rows. Deletion cascades. Reconnection receives a fresh grant. Inactive grants fail network_live even before cleanup.

GET /api/v1/admin/network/domains and the authenticated domain snapshot include edge_settings and revision. PUT /api/v1/admin/network/edge-settings accepts the full settings object and the revision just read, for example

```json
{"revision":7,"settings":{"enabled":false,"strategy":"session","automatic":true,"timeout":30,"failures":1,"recovery":1,"cooldown":60,"attempts":5,"draining":[]}}
```

These settings are the migration defaults. Read access requires domains_view and updates require domains_save. The write and network_edge_settings_audit insert share one SQL statement with the authenticated actor. The admin GET and successful PUT also return an opaque `edge_settings_version` representing the persisted settings only. Updated clients send that value with the original revision and settings. Unrelated policy revisions (including allocation reconciliation) do not invalidate it. A changed settings token or enabling without shared allocations returns 409; reload before resubmitting. Legacy clients omitting the token still use the strict global revision check. Both paths retain the global revision increment and atomic audit insert. No database migration is required. Nodes receive changes on policy refresh. Keep disabled throughout mixed-version operation.

| Setting | Meaning |
| --- | --- |
| enabled | Off preserves legacy rotation. On selects one logical agent before choosing an address. |
| strategy | session retains the assignment. domain adds the normalized question name to the grant scope, bounded at 4,096 total rows per entitlement. client uses canonical source IP to rank candidates after authorization. round_robin advances a shared sequence on initial placement and replacement. |
| automatic | Allow replacement on loss of health. No automatic failback. |
| timeout | 5–300 seconds, capped by existing offline limits. |
| failures | 1–10 missed timeout windows before reassignment. Stale addresses stop being served immediately. Explicit offline state is immediate. |
| recovery | 1–10 consecutive health reports before accepting new assignments. A registration counts as a report. A gap longer than the configured timeout resets the counter. |
| cooldown | 0–3,600 seconds between replacements. First failure can switch immediately. |
| attempts | 1–100 successful replacements per binding. Errors do not consume the limit. |
| draining | Up to 128 exact agent IDs. Excluded for new assignments and replacements. Healthy existing assignments stay. |

## Internal contract

POST /api/v1/internal/network/edge-selection requires X-Network-Control-Key on the trusted control channel. DNS Control sends Entitlement, IP, Mode, Domain (matched lease domain or empty for dynamic Gaming), Name, Candidates, Revision and Probe. Response contains agent. Probe reads do not persist a binding or advance rotation. Do not expose this endpoint publicly.

SelectEdge takes a row lock on the active grant, checks subscription, user, mode, IP, quota, liveness and revision, then rechecks agent health and the requested active lease or dynamic capability. The primary key is (entitlement_id, scope). New session placement ranks the greater of binding count and recent online SNI flow count relative to SNI capacity. Existing PollAllocations still enforces domain slot limits. Slots are not bandwidth or TCP connection limits. A healthy binding with no applicable replica fails closed. No lease, route, reservation or usage journal is created by selection. There is no implicit cross-region preference or migration of existing sockets.

Use TEST_DATABASE_URL only with a disposable migrated database. Run go test ./... and EDGE_LOAD_TEST=1 go test -count=1 -run TestEdgeLoadPostgres -v ./internal/dnsregistry separately from other policy writers. The load test creates synthetic users and temporarily changes settings. It measures the handler and PostgreSQL pool, excluding DNS, network transit and caches.

## CNAME-aware session affinity

Deploy Backend first, then all DNS Control replicas, then Web. Keep this opt-in
disabled during mixed versions. No migration, environment, Compose or restart
change is needed for a settings edit. The existing domains snapshot carries
four optional edge_settings fields. PUT /api/v1/admin/network/edge-settings
requires domains_save, the complete settings object and the current revision
and settings version. The existing JSONB update, audit insert and revision
advance remain atomic. Refresh the GET snapshot after saving. Old full-object
writers can drop unknown fields, so upgrade all writers before activation.

* cname_enabled defaults to false. Enabling requires enabled=true, session
  strategy, shared allocations and both positive limits.
* cname_depth accepts 1–16 links and cname_ttl accepts 1–300 seconds. The UI
  proposes 8 and 30. Zero represents unset only while disabled.
* cname_diagnostics defaults to false. It controls bounded DNS event logging.

No alias table or new assignment scope exists. The entitlement still owns
the binding and the canonical target never authorizes a new domain.
Disable cname_enabled and confirm snapshot convergence before rollback.
A settings rollback cannot flush existing client DNS caches.
