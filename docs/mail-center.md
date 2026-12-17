# Mail Center API

All requests use the existing authenticated admin session at /api/v1/admin/mail.
The module defaults to off. Set `MAIL_CENTER_ENABLED=true`, `MAIL_DOMAINS`, `MAIL_CENTER_KEY` (32 random bytes encoded as hex) and `MAIL_TLS_NAME` (the certificate DNS name) together after provisioning.
Keep the key separate from the database and back it up. All routes require mail_center. Access administrators still need account grants to read or send.

* GET /accounts returns authorized accounts and canSend. GET /manage returns all configurations for mail_manage.
* POST /manage saves address, name, quota (bytes), signature, enabled, aliases and grants (user ID and send flag). DELETE /manage requires mail_delete and confirmation matching the address. Deletion retires access and retains Maildir.
* POST /messages accepts account (empty for unified), folder, query and page (zero based). POST /read takes account, folder, validity and uid. POST /action adds action.
* POST /send accepts account, to, cc, bcc, subject, body, files, requestId and optional reply reference. POST /draft stores a draft. Request IDs are UUIDs. Pending sends after transport failure require queue reconciliation before a new attempt.

## Operations and security

Set MAIL_CENTER_ENABLED=true only after migration 133, the Platform lookup role and the private Dovecot and submission endpoints are ready. MAIL_DOMAINS is a comma-separated allowlist identical to Postfix. The feature defaults off. SMTP_HOST, SMTP_FROM, authentication tokens, email events and the notification worker are independent. Admin access requires mail_center. Grant mail_manage only to operators trusted to assign readers and senders. A manager can grant themselves access. Grant mail_delete separately for retirement or irreversible message deletion. Revoking mail_center removes access on the next API request.

GET /domains and POST /domains (name, enabled) manage the configured domains. GET /usage reports IMAP quota consumption and unread counts for granted accounts. Forwarding copies to another local, enabled mailbox without a forwarding chain. Rotate an account secret by setting rotate on /manage. The key encrypts high-entropy account secrets using AES-GCM with address binding. Rotate accounts after suspected credential exposure. Changing the master key without re-encrypting existing rows makes them inaccessible.

Use /action for read, unread, star, unstar, important, normal and folder names. A message reference is a mailbox UUID, folder, UIDVALIDITY and UID. POST /purge requires a Trash reference, mail_delete and confirm=true. Maildir is authoritative. IMAP searches fetch envelopes for the requested window. Responses and attachment data must stay out of application logs and caches. HTML uses a formatting-only allowlist. The UI downloads attachments as opaque files. Treat every file as untrusted.

The send ledger reserves a UUID per actor before SMTP DATA. Accepted means the relay took responsibility. It does not prove remote delivery. Reconcile uncertain or pending results with the Postfix queue. Avoid issuing a new ID for the same operation. `accepted_without_copy` indicates IMAP append failed. Retain mail_audit and mail_sends according to your retention policy. The down migration removes this metadata, so back it up first.

Run go test ./... with TEST_DATABASE_URL pointing at a migrated disposable PostgreSQL database. For the cross-service test use an isolated Platform stack with domains example.test and second.test, MAIL_TEST_DATABASE_URL, MAIL_CENTER_ENABLED=true, MAIL_DOMAINS, MAIL_TLS_NAME, MAIL_CENTER_KEY and SSL_CERT_FILE pointing at the test CA. Run go test -count=1 -v ./internal/mailcenter inside both backend mail networks. This creates disposable mailbox data. Never use a production database.

MAIL_ATTACHMENT_BYTES can lower the 6 MiB total outbound attachment limit. The total encoded message must fit 9 MiB. SMTP_FROM is reserved for transactional sending and cannot be assigned through mailbox management. A grant does not bypass the mail_center section requirement. Draft recipients include Bcc on reload. Bcc is omitted from transmitted headers.

## Client integration checklist

1. Load `GET /accounts` and offer only entries with `canSend=true` as senders. Account identifiers are UUIDs. Never submit a user-entered From header.
2. For a unified page, post `{"account":"","folder":"INBOX","page":0}` to `/messages`. Use the returned `Account`, `Folder`, `Validity` and `UID` together. Refresh the list if the mailbox validity changes.
3. For replies, pass those four fields as `reply`. The server selects the receiving account and checks its send grant again. Each item in `files` has a `Name` and base64-encoded `Data`.
4. Generate a fresh UUID for each intended send. Reuse the same `requestId` on transport retries. For `pending` or `uncertain`, reconcile the queue before sending again. For `accepted_without_copy`, check IMAP storage before taking further action.

See the [Platform runbook](https://github.com/Wraplink/platform/blob/main/docs/mail-center.md) for DNS, certificate, backup and rollback procedures.

## Mailbox editor

`POST /api/v1/admin/mail/administrators` requires both Mail Center and mailbox management access. Submit `{"search":"mina"}` for up to 25 active access administrators or users granted `mail_center`, filtered by name or email. The result is an array of `id`, `name` and `email` objects. Search terms stay out of URL logs.

Management responses include names and email addresses on assigned grants. Save each grant as `{"user":"<administrator UUID>","send":false}`. The server checks eligibility again and rejects duplicate assignments. An existing inactive grant can be retained or removed but cannot gain send rights. Quotas are positive integer bytes. The editor defaults to 1 GiB (1,073,741,824 bytes). Invalid values return a stable `code` with HTTP 400. Load the backend change before the updated editor.
