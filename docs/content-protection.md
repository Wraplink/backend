# Content protection • Backend contract v1

Require matching node acknowledgments before rollout. See the platform rollout guide and test results. The migration starts disabled, with no selected modes or sources. Existing domain and accounting tables and responses remain unchanged.

## Configure and operate

Apply migration 000131 with the regular migrate runner. Leave WRAPLINK_CONTENT_SOURCES unset for no worker. To approve feeds set it to a JSON object mapping up to 32 stable names to HTTPS URLs, identical on all Backend replicas. For example, a **synthetic** configuration is `{"lab":"https://feeds.example.test/domains.txt"}`. Give a changed URL a new ID. Only the operator can approve a URL. Never embed credentials. Restrict network egress to approved public feed hosts.

No feed is bundled or selected. [HaGeZi licensing](https://github.com/hagezi/dns-blocklists#readme) identifies GPLv3 and requires the license to accompany redistribution. Commercial use is possible under GPLv3. Preserve notices, provide corresponding source when required and meet license obligations for modified lists. The license does not convey separate upstream rights. [StevenBlack hosts](https://github.com/StevenBlack/hosts/blob/master/license.txt) carries an MIT notice for the project. Its composite hosts format requires separate input-rights review and conversion. Obtain distribution clearance before approving any feed, particularly when nodes are operated by another entity. The artifact protocol does not deliver license files.

Select one active source. Only UTF-8 lines containing one domain, blank lines and full-line # comments are supported. No hosts, wildcards, URLs or adblock syntax. The worker polls once per minute. A database advisory lock serializes replicas. Default interval is 360 minutes. At most two 25-second HTTPS attempts per run, no redirects, proxy or compressed transfer, public addresses pinned at dial time. Maximum 64 MiB input and output, 2048 bytes per input line, one million unique domains. Empty, malformed, less than half or more than double the active count fails the whole refresh. This guard measures count only. Review upstream provenance independently. SHA-256 protects artifact integrity after ingestion and cannot authenticate a compromised publisher.

Monitor failure, checked_at, active_id and next_check. Failures emit a structured stage and retry after 15 minutes. A validation or size alarm requires review of the approved feed. No external notification delivery is wired here. Successful unchanged checks update checked_at. A failed refresh never advances the active pointer. Rollback pauses the worker for that feed. Investigate before reselecting it. Disable with a settings write using enabled false. Keep historical tables, TLS, sessions and accounting data intact.

## HTTP contract

Admin base path is /api/v1/admin/network/content-protection. Existing authentication and PermissionDomainPolicies apply. Each change includes the generation from GET and writes an audit event with the admin ID. A 409 requires reload. Requests are limited to 1 MiB. Settings replace the entire mode map.

|Method and suffix|Body or result|
|---|---|
|GET|Generation, desired settings, approved IDs, selected source, interval, last check, next check, failure, active ID and up to five retained snapshot metadata rows|
|PUT /source|{"generation":1,"source":"lab","interval_minutes":360} or use an empty source to pause. Allowed interval 60–10080 minutes.|
|POST /sync|{"generation":2} queues the next worker tick. Poll GET for completion.|
|PUT /settings|{"generation":4,"settings":{"enabled":false,"modes":{"proxy":{"adult":true,"allow":["ok.example.test"],"deny":["blocked.example.test"]}}}}|
|POST /rollback|{"generation":5,"snapshot":1} selects a retained integrity-checked artifact under a new generation.|

Mode keys are gaming, developer and proxy. An absent key has no effect. Adult activation requires a valid snapshot. A mode accepts at most 4096 exceptions. Safe search, YouTube and strict flags can be staged while disabled. Verify provider behavior in the target region before enabling.

Nodes use GET /api/v1/internal/network/content-protection over authenticated TLS with the existing X-Network-Control-Key. Require schema 1 and a positive generation. Read settings, checked_at, artifact and sha256. Fetch the active artifact via the same endpoint with ?artifact=ID. On an outdated ID refresh the manifest. The body is a sorted, unique sequence of lowercase IDNA ASCII names with LF terminators. Hash the exact bytes and validate before activation. Never log the key, body or browsing data.

Consumers must retain existing hard denials and authorization. Evaluate each name and alias independently. Custom deny wins, allow suppresses adult matches only, and Pass resumes ordinary routing and address validation. Recheck active sessions on generation change. A missing mandatory snapshot must fail closed. Nodes POST /ack on the internal base path after atomic activation and during refresh. Compare generation and digest and require ready status within two minutes. Compare reporting nodes with inventory to identify missing nodes.

## Restricted destinations

- www.google.com, images.google.com and www.google on ca, co.uk, de, fr, com.au and co.in use forcesafesearch.google.com.
- bing.com and www.bing.com use strict.bing.com.
- duckduckgo.com and www.duckduckgo.com use safe.duckduckgo.com.
- www.youtube.com, m.youtube.com, youtubei.googleapis.com, youtube.googleapis.com and www.youtube-nocookie.com use restrict.youtube.com.

The local lab checks synthetic records. Requests to [Google](https://support.google.com/websearch/answer/186669?hl=en), [YouTube](https://support.google.com/a/answer/6214622?hl=en), [Bing](https://www.bing.com/safesearch/help) and [DuckDuckGo](https://duckduckgo.com/duckduckgo-help-pages/features/safe-search/) returned HTTP 403 here. Confirm current vendor instructions, certificate validity and forced results including Images before production use.

## Measurements

Run `go test ./protection -bench . -benchmem -benchtime=250ms -v` on Linux. A suffix map uses one lookup per DNS label until a hit. It avoids per-node allocations of a pointer trie and is simple to replace atomically. No head-to-head trie benchmark was run.

|Synthetic names|Load wall|Load CPU|Retained heap delta|Disabled|Enabled suffix hit|
|---:|---:|---:|---:|---:|---:|
|100,000|62 ms|66 ms|5.90 MB|3.63 ns|462 ns|
|500,000|582 ms|603 ms|39.96 MB|3.54 ns|552 ns|
|1,000,000|1317 ms|1419 ms|79.92 MB|3.72 ns|494 ns|

Single local run on Linux amd64, Xeon Platinum 8573C, GOMAXPROCS=2. Zero allocations per measured ASCII lookup. Excludes artifact construction, network traffic and peak memory during replacement. Budget for concurrent old and new indexes plus input buffers. Disabled timings measure the overlay alone. See platform/docs/content-protection-results.md for service measurements.

CI runs the two packages under the race detector. TEST_DATABASE_URL must point to a disposable database. The lifecycle test creates an isolated schema and exercises up/down/up, conditional refresh, failure retention, stale writes, rollback, corruption and disable.

## Social Networks and Messaging Applications

Apply Backend migration 136 after 135, upgrade Backend, then DNS Control, Agent and Proxy, then Web. Keep selections empty until every enrolled node runs the same catalog. Older strict manifest readers reject unknown fields. Existing modes default to no selections. No new runtime environment variables, volumes or Compose changes are needed. Use the existing enrollment, HTTPS control URL and private cache directory.

In Admin → Network → Content Protection enable protection and the intended mode. Select individual apps or all current entries, then save. Repeat independently for Gaming, Developer and Proxy. Clearing the selection removes only this restriction. LinkedIn has no catalog entry. Independent security, numeric-IP and custom denies still apply. Select all saves the current IDs, so new entries require review.

The settings PUT accepts an optional array of unique IDs such as `"social":["telegram","wechat"]` inside each mode. The status GET returns `social_catalog` and per-node `social` counters keyed by `mode:app`. Counts are process-lifetime decisions, not unique users or packets dropped in kernel rules. Changes use the existing generation check and content_audit transaction. Check generation, readiness and last report per expected node. Missing or stale nodes require checking enrollment, clock, control authentication, cache permissions and synchronization stage logs. Invalid selections never replace a valid snapshot. Last-known-good and expiry rules remain in force.

The source of truth is Backend protection/social.json. Version, UTC review date, category and source apply to all entries. Each domain covers itself and dot-boundary subdomains. Prefixes apply to all ports. Review [V2Fly domain-list-community](https://github.com/v2fly/domain-list-community) as candidate data and [MetaCubeX rule sets](https://github.com/MetaCubeX/meta-rules-dat) for cross-checks. Aggregated provider groups can span unrelated products. Never ingest them automatically. Verify ownership, shared hosting and licensing per change. Only [Telegram's published prefixes](https://core.telegram.org/resources/cidr.txt) are included. Do not infer other ranges from DNS or ASN membership.

Bump the catalog version and date, preserve stable IDs, copy the file to each node's internal/protection directory, run Go tests and the Platform parity lab, and pin reviewed commits before release. Catalog changes require a coordinated binary rollout. Normal selections hot reload. To roll back, clear removed IDs first, wait for acknowledgments, then restore the prior tested builds together. Adult feed rollback does not change this catalog.

DNS sees managed queries, aliases and forwarded address answers. Agent uses visible SNI, numeric upstream candidates and assigned Full Route TCP/UDP leases. Proxy checks HTTP authority, CONNECT, SOCKS destinations, aliases and resolved addresses before dialing and revalidates open tunnels. WrapLink V2Ray profiles use those same HTTP or SOCKS outbounds. No TLS interception or payload inspection. ECH, unrelated relays, shared IPs, unlisted federated instances, third-party proxies, overlapping app infrastructure and traffic outside managed paths limit coverage. External DNS alone cannot hide a known dedicated IP from the proxy. No claim of complete blocking.
