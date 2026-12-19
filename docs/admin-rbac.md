# Administrative access

Merge backend first. Apply migration 137 before serving the updated API, then release web. The platform already runs the migration chain. No environment changes are needed. Keep Mail Center behind its existing feature switch.

137 replaces the two permission checks in one transaction. It can be repeated. It inserts no grants and preserves events. The down migration refuses to drop support for values still referenced by assignments or history. Roll back web first and leave the expanded checks in place if new keys are in use. Never delete audit history to force a rollback.

## Assignment contract

Every path below is relative to `/api/v1/admin` and requires an authenticated user. GET `access/me` returns effective capabilities from the database. The session supplies identity only. Revocation applies on the next request. Access administrators inherit the nonfinancial sections, including payment method configuration. The two independent roles for reviews and discounts are required for delegating their respective bundles or child actions. The bootstrap creates all three memberships. The access role itself is never assignable.

GET `access/permissions` lists up to 500 assigned accounts. Add `?userId=<uuid>` for an exact lookup, including a user without grants. Responses contain direct sections and the existing paymentReview and discountAdmin flags. Protected and deleted accounts are excluded. PUT `access/users/{userID}/permissions` accepts two arrays of direct keys, for example `{"expected":["tickets_view"],"assigned":["tickets_reply"]}`. Under a user row lock, the server compares the snapshot, checks delegation authority, applies only differences and audits each change in the same transaction. Success returns 204. A stale snapshot returns 409. Reload before retrying. The original PUT with a final `/{permission}` and `{"enabled":true}` remains available. Both paths reject unknown keys, self-edits, access administrator targets, deleted and nil accounts. Authentication failures return 401 and insufficient authority returns 403.

## Sidebar and endpoint map

Actions include their own view unless stated otherwise. A bundle in the last column preserves a previously supported assignment. Bundles are evaluated at request time. No generic wildcard grants future actions.

| Menu and resource | Method and path → permission | Existing bundle or dependency |
|---|---|---|
| Overview / Admin Home | GET access/operations, PUT access/operations/reads → dashboard_view with per-source checks | Any active admin grant opens the shell. Dashboard alone grants no report data. Users, orders including revenue, network, tickets, contacts, receipts, email and mail follow their own views. Permission activity requires access and decision activity requires payment_review. |
| Users / Directory | GET access/users → users. PATCH access/users/{id}/status → access for suspend, restore, delete or release email | Bootstrap and other access admins are protected |
| Users / Permissions | GET access/permissions and both assignment PUTs → access | See delegation rules above |
| Users / Authentication | GET auth/google/settings → auth_view. PUT → auth_update | authentication |
| Orders / Orders | GET access/orders → orders | Read-only |
| Orders / Reviews | GET payment-reviews/{receipts,wallet-receipts} and /{id}/attachment → receipts_view. POST /{id}/decision → receipts_decide for orders or wallet_decide for deposits | payment_review |
| Plans / Catalog | GET plans/ → plans_view. PUT → plans_save (create and update share an upsert). DELETE plans/{code} → plans_retire | plans |
| Plans / Starter | GET starter-policies/ → starter_view. POST → starter_create. PATCH /{id} → starter_update | starter_plans. The plan picker also needs plans_view |
| Network / Overview and infrastructure | GET network/{agents,dns-controls,ip-reservations,usage/holds} → network_monitor. POST network/usage/reconcile → usage_reconcile. DELETE network/nodes/{type}/{id} → nodes_delete. DELETE network/ip-reservations/{id} → ip_release. GET and PUT network/connection-lifecycle → lifecycle_manage | network_manage includes these actions and monitoring. The four operational grants include network_monitor |
| Network / Online users | GET network/sessions → sessions_view. POST /{id}/disconnect and GET network/disconnect-commands/{id} → sessions_disconnect | network_monitor includes the view and network_manage includes disconnect |
| Network / DNS queries | GET network/dns-queries → dns_view. DELETE → dns_clear | network_monitor and network_manage respectively |
| Network / Proxy | GET network/proxy/{nodes,authorizations} → proxy_view. PUT nodes/{id} → proxy_update. DELETE authorizations/{id} → proxy_revoke | network_monitor includes view and network_manage includes both changes |
| Network / Blocked networks | GET and PUT network/proxy-blocked-networks → blocked_manage | domain_policies |
| Network / Domain policies | GET network/domains and dns/domains/ → domains_view. POST or PUT on supported collection or item → domains_save. DELETE item → domains_delete. GET network/route-agent-ips → domains_view or network_monitor | domain_policies |
| Network / Content protection | GET network/content-protection → protection_view. PUT settings or source, POST sync or rollback → protection_manage | domain_policies |
| Tickets / Support | GET support/tickets and /{id} → tickets_view. POST /{id}/messages → tickets_reply. PATCH /{id}/status → tickets_status | support |
| Tickets / Contact messages | GET contact-messages → contacts_view. PATCH /{id}/status → contacts_update | contact_messages |
| Mail / Inbox | GET mail/{accounts,usage,unread} and POST mail/{messages,read,action,send,draft} → mail_center plus mailbox grants. POST mail/purge also needs mail_delete | Mailbox send rights remain independent |
| Mail / Accounts and domains | GET or POST mail/{domains,manage}, POST mail/administrators → mail_center and mail_manage. DELETE mail/manage also needs mail_delete | Neither manage nor delete implies inbox access |
| Config / Email notifications | GET email-notifications/{events,marketing-settings,settings,statistics,deliveries,audit,publications,publications/{id}} → email_view. PATCH events/{code} or PUT settings or marketing-settings → email_settings. POST test → email_test. POST messages → email_message. POST publications and /{id}/{cancel,confirm} → email_publish | email_notifications. Recipient directory searches need users |
| Config / Payment methods | GET payment-reviews/cards → methods_view. POST cards → cards_create. PATCH cards/{id} → cards_update. PUT methods/{method} → methods_update | payment_methods |
| Config / Discounts | GET payment-reviews/discounts → discounts_view. GET discounts/customers and POST discounts → discounts_create. POST /{id}/disable → discounts_disable. POST /{id}/send-email → discounts_email | discount_admin |

Internal node routes, customer preferences and personal ticket endpoints retain their separate authentication and ownership checks. They are outside the staff catalog. No existing direct key was removed. In particular, overlapping section and action permissions are intentional for legacy accounts.

Run `go test ./...` with TEST_DATABASE_URL pointing to a disposable migrated PostgreSQL database. The payments suite replays migration 137 against temporary table copies, exercises live grants and revocation, and checks stale updates, role scope and protected accounts.

## Administrator directory

Access administrators use GET /api/v1/admin/access/permissions with scope=admins or scope=eligible, optional search, page (one-based), and limit (default 50, maximum 100). The response contains users, including name and direct assignments, and hasMore. Matching is literal and case-insensitive across full name and email, including the login name before @. Users have no separate username column. Proxy credentials are unrelated. Only active, verified users without grants are eligible. Both lists exclude deleted and protected accounts, including the caller. Existing userId lookup and unpaged requests remain supported.

Deploy this backend before the web directory. No schema change is needed. Roll back the web client first. Promotion, edits and revocation use the same audited PUT with expected and assigned arrays. An empty assigned array removes all delegated access. Never insert an access_admins record for ordinary promotion. Access is recalculated from grants on authenticated requests.
