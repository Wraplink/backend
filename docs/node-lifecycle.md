# Node lifecycle API and persistence

GET and PUT /api/v1/admin/network/nodes/{type}/{id}/status use the authenticated admin router. Encode the stable ID as one URL segment. Types are dns, edge and proxy. DNS and edge reads use network_monitor, writes use nodes_delete. Proxy reads use proxy_view and writes use proxy_update. Existing parent grants and access administrators apply.

Send JSON `{"enabled":false,"reason":"Maintenance"}` or `{"enabled":true}`. The reason is optional and limited to 500 characters. Repeating a state does not replace the actor, timestamp or reason. GET returns 200. PUT returns 202 while the node has not acknowledged and 200 when no synchronization is pending. Handle 400 for invalid input, 401 or 403 for access failures, 404 for missing or mismatched IDs and 503 for unavailable storage. Re-read on ambiguous transport failures.

The response includes enabled, eligible, exclusion, alternative, sessions, routes, allocations, changed, reason and pending. Counts on a transition describe the pre-change snapshot. Sessions use recent agent reports. DNS does not own agent sessions. Eligibility is a node-level estimate. Each actual request is subject to its protocol and session checks. Endpoint edits must match current disabled state. A stale proxy edit returns 409.

Migration 152 retains network_agent_health.proxy_disabled as the administrative exclusion bit for both agent kinds. network_dns_admin persists resolver inventory and intent. network_node_events stores actor, reason, impact and application times. network_excluded_addresses preserves edge addresses after lease removal. network_proxy_recovery holds session-only recovery work. Only a matching X-Node-Applied revision from the authenticated poll path confirms a change. The node must acknowledge re-enablement before normal selection resumes.

Status changes acquire the inventory advisory lock, allocation revision lock and node row. Disablement removes leases, affinity and proxy tickets, fences route generations and revokes obsolete session bindings without deleting subscriptions. A fresh proxy binding must be applied before ticket issuance. Control traffic and final usage settlement remain available.

Run scripts/check-edge-release.sh before upgrade. Apply 152 after 151 with a verified backup. To downgrade, isolate affected nodes, drain recovery, resolve disabled DNS and edge restrictions and stop writers. Down archives node events and retains proxy restrictions. See the Platform node lifecycle runbook for service ordering, fallback and cache limitations.
