# Admin operations contract

Authenticated GET /api/v1/admin/access/operations returns a JSON object of permitted queue summaries plus reads (category to opaque version). Supply both from and to as inclusive Tehran YYYY-MM-DD dates, at most 366 days, to include daily business series and snapshots. Missing means unauthorized, null means unavailable. PUT /api/v1/admin/access/operations/reads accepts a JSON object of visible category to version and updates only this administrator's acknowledgments. GET /api/v1/admin/mail/unread returns the combined unseen count and mailbox revision for granted inboxes. No message content is returned.

## Permissions and calculations

The routes reuse effective section grants. Access administrators inherit sections, payment review requires the separate reviewer grant and network management includes monitoring. Mail requires both Mail Center access and an enabled account grant. Read acknowledgments are isolated by authenticated user and category. A new queue revision makes that category unread again. Acknowledgment never updates support, payment, IMAP or agent records. The customer notification feed remains independent.

GET with reportOnly=1 and dates skips queue reads. Reports use half-open Tehran calendar windows through the day after the inclusive end. Revenue sums succeeded subscription payments by completion date and currency in minor units. Wallet deposits, failed attempts, cancellations and refunds are excluded. The existing partial unique index prevents duplicate successful subscription payments. Previous revenue covers the preceding equal duration. No growth rate is shown against zero.

Users include all registered rows. Daily registrations and order creation use created_at. Successful orders are confirmed, active or expired. Failed orders count pending or cancelled orders with a failed attempt once. Pending and failed can overlap. Activations use activated_at. Active and expired counts reflect current status and expiry. Expiring means active and due within seven days. Top plans use the order snapshot. Activity returns at most 16 recent events from permitted sources, up to eight per source.

Open tickets include new and customer-reopened conversations. The firstReply count identifies those with no previous staff message. Staff responses normally move tickets to pending. Receipts awaiting verification are split between orders and wallet. Failed subscription payments cover the preceding 24 hours. Contact queues use lifecycle status. Failed email jobs use the transactional outbox. Agent health uses the configured heartbeat cutoff and online status. Live sessions require a report within 45 seconds. Traffic is bytes for these sessions, grouped by current user mode with explicit proxy transport and unknown mode retained. It is not billing history. Capacity compares non-proxy sessions to online SNI and route slots.

Filtered routes accept queue=pending or failed on access/orders, period=day on contact-messages and status=failed on email-notifications/deliveries. Mail messages accept unread=true for IMAP UNSEEN. The mailbox summary uses STATUS and read-only EXAMINE with a date-only fetch, never message bodies.

## Rollout and recovery

Back up PostgreSQL. Apply migrations 000134 and 000135 through the usual migration runner before starting Backend and then Web. Schedule index creation outside high write traffic. No new runtime secrets or Platform changes. Existing MAIL_CENTER_ENABLED, credentials and Dovecot connectivity remain required for mail. Ensure the email outbox schema has been initialized. On partial results check permissions, schema, database connectivity, IMAP TLS and heartbeat freshness. Missing grants intentionally omit sections. A failed query returns null. Roll back Web before Backend. The 134 down migration removes only the new indexes and acknowledgments.

For a disposable PostgreSQL 17 database apply all migrations and internal/emailnotifications/schema.sql, set OPERATIONS_TEST_DATABASE_URL and run go test ./internal/payments -run 'TestOperationsDatabase|TestReportingPeriod' -count=1. Set TEST_DATABASE_URL to run the broader database tests.

## Contact lifecycle

Migration 135 preserves every message and initializes it as new, including historical messages with unknown disposition. GET /api/v1/admin/contact-messages supports status=actionable or one of new, in_progress, answered, closed. The default returns all statuses. Existing search, pagination and optional period=day bookmarks still work. Each message includes status, version, changedBy (administrator UUID), changedByName and changedAt. Initial audit fields are null.

PATCH /api/v1/admin/contact-messages/{id}/status accepts {"status":"answered","version":0}. All transitions, including reopening, require contact_messages or access administrator privileges. The actor comes from the authenticated session. A transaction locks the message and records the old and new status, actor and database timestamp in contact_status_events. Same-state saves are no-ops. Stale versions return 409, unknown IDs 404 and invalid input 400. Answered records an administrator decision and does not send mail. New and in_progress count regardless of age. The oldest age uses the original receipt time.

Apply migrations 134 and 135 in order before deploying Backend then Web. Review historical messages in Tickets after rollout. Back up contact_status_events before rolling back 135, which removes status metadata and history but preserves all message bodies. Roll back the applications first.
