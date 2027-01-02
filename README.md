## Bootstrap administrator

Set both `WRAPLINK_BOOTSTRAP_ADMIN_EMAIL` and `WRAPLINK_BOOTSTRAP_ADMIN_PASSWORD` in the backend container environment before first startup. The password must be at least 16 characters. Do not commit these secrets to Git.

At startup, the backend creates the administrator when the email does not exist and grants the existing `access_admins`, `payment_review_admins`, and `discount_admins` privileges. If the email already belongs to a non-administrator account, startup fails rather than promoting it.

For an existing administrator with the configured email, changing the environment password and **recreating the backend container** updates the Argon2id password hash and revokes existing sessions. Unchanged passwords do not trigger a rewrite. The configured environment password remains authoritative on each restart.

```sh
docker compose -f compose.yml -f compose.prod.yml up -d --build --force-recreate backend
docker compose -f compose.yml -f compose.prod.yml logs --tail=100 backend
```

Production deployments must also set `security.secure-cookies: true` in the active configuration. Environment variables in `.env` are not automatically passed into containers unless referenced by Compose `environment:` or `env_file:`.

[Crypto checkout API and settlement](docs/crypto-payments.md)


## Required startup data
After PostgreSQL is connected, the backend runs an idempotent reference-data bootstrap before starting the HTTP server.

Missing default plans are inserted automatically. Existing plans with the same `code` are never overwritten, so later pricing/quota changes survive application restarts.

| Code | Name | Price | Currency | Duration | Traffic |
| --- | --- | ---: | --- | ---: | ---: |
| `starter` | Starter | 1,000,000 | IRR | 30 days | 50 GiB |
| `gamer` | Gamer | 2,500,000 | IRR | 30 days | 150 GiB |
| `pro` | Pro | 5,000,000 | IRR | 30 days | 500 GiB |

The bootstrap is intentionally limited to system/reference data. It does not create users, wallet balances, payments, or subscriptions.

## Development wallet deposits
Production wallet credit must come from a trusted payment-provider settlement flow. For local development only, the backend can expose a protected settlement endpoint.

Generate a development settlement key:

```shell
export PAYMENTS_DEV_SETTLEMENT_KEY="$(openssl rand -hex 32)"
```

When `app.environment` is not `production` and this variable is set, the route below is registered:

```text
POST /api/v1/dev/deposits/{depositID}/settle
X-Settlement-Key: <PAYMENTS_DEV_SETTLEMENT_KEY>
```

Create a deposit first with the authenticated API:

```text
POST /api/v1/me/deposits
Idempotency-Key: <unique-key>

{
  "amountMinor": 5000000,
  "currency": "IRR"
}
```

Then settle it in development:

```text
POST /api/v1/dev/deposits/{depositID}/settle
X-Settlement-Key: <PAYMENTS_DEV_SETTLEMENT_KEY>

{
  "providerReference": "dev-reference-001"
}
```

Settlement is transactional and idempotent. A successful settlement creates a gateway payment record, credits the wallet, writes a wallet ledger entry, and marks the deposit succeeded. Replaying the same settlement does not credit the wallet again.

`PAYMENTS_DEV_SETTLEMENT_KEY` must be at least 32 characters when configured and must be empty in production.

## Network access and traffic usage
On a fresh standalone checkout, run `cp config.yml.example config.yml` and edit the local `config.yml`. Keep your existing config when upgrading.

Connection details are environment-specific and are configured under `network` in `config.yml`. The authenticated access endpoint returns those details only when the user has a current active subscription.

```text
GET /api/v1/me/network/access
GET /api/v1/me/usage?days=30
```

Access status is derived independently from the subscription lifecycle and can be `active`, `quota_exhausted`, or `expired`.

Trusted edge/master services can report traffic deltas through an internal idempotent endpoint. Enable it with a secret of at least 32 characters:

```shell
export NETWORK_USAGE_INGEST_KEY="$(openssl rand -hex 32)"
```

```text
POST /api/v1/internal/usage/reports
X-Usage-Key: <NETWORK_USAGE_INGEST_KEY>
Content-Type: application/json

{
  "reports": [
    {
      "reportId": "edge-eu-1:counter-123:2026-10-14T12:00:00Z",
      "subscriptionId": "<subscription-uuid>",
      "source": "edge-eu-1",
      "uploadBytes": 1048576,
      "downloadBytes": 5242880,
      "reportedAt": "2026-10-14T12:00:00Z"
    }
  ]
}
```

A report ID can be retried safely. The same report ID with the same subscription/source/byte counters is returned as already applied; reusing it with different usage data is rejected. Usage reports are preserved in `traffic_usage_reports`, while `user_subscriptions.used_bytes` remains the fast aggregate used for quota enforcement.


## Per-user connection mode (Smart / Gaming / Streaming)

Apply migration **000017_user_connection_modes** before deploying the backend:

```sh
set -a
source .env.local
set +a
migrate -path migrations -database "$DATABASE_URL" up
```

The authenticated user can select a persistent mode even while disconnected:

```http
GET /api/v1/me/network/mode
Authorization: Bearer <access-token>
```

Returns `{"mode":"smart"}` (default), `{"mode":"gaming"}`, or `{"mode":"streaming"}`.

```http
PUT /api/v1/me/network/mode
Authorization: Bearer <access-token>
Content-Type: application/json

{"mode":"gaming"}
```

Invalid modes return HTTP 400; a valid PUT returns the saved mode. The choice is per user, not a global DNS server mode. The internal entitlement snapshot contains `connectionMode` for each active client IP so dns-control can apply tagged managed domain rules. DNS-control's refresh interval determines propagation delay (normally about 10 seconds). Mode changes do **not** alter the allocated DNS IP addresses, accelerate traffic, or guarantee a specific bypass without suitable provisioned DNS/edge rules.

Deploy in order: apply DB migration, deploy backend, deploy dns-control rule support, then deploy web. Add `connection_modes: ["gaming"]` or `["streaming"]` to eligible managed domain entries in dns-control's configuration; untagged rules remain available in all modes and Smart retains all managed rules.

## Google registration and sign-in

1. Apply database migrations, including `000099_google_auth`.
2. Create an OAuth client of type **Web application** in Google Auth Platform. Add an authorized redirect URI that points to the backend callback on the public site, such as `https://wraplink.ir/api/v1/auth/google/callback`. The backend needs outbound HTTPS access to `oauth2.googleapis.com` and `openidconnect.googleapis.com`.
3. Set `GOOGLE_OAUTH_CLIENT_ID`, `GOOGLE_OAUTH_CLIENT_SECRET`, and `GOOGLE_OAUTH_REDIRECT_URI` in the backend environment and restart the backend. The redirect URI must exactly match the Google configuration and use the same API host that the browser uses for authentication. Use HTTPS in production. For local development, use the same hostname for the frontend and API with different ports, such as `http://localhost:3000` and `http://localhost:7080`.
4. As an access administrator, open **Admin → Authentication** and enable **Allow Google registration and sign-in**. The setting defaults to off.

Google sign-in sends new users to registration, where they must accept the agreements and select **Register with Google**. Google registration requires the current terms and privacy consent and uses the registration CAPTCHA when configured. Google accounts sign in using their Google identity. An email already in use cannot be registered with Google, and password reset is available only for accounts with password credentials. Turning the setting off blocks new Google sign-ins and registrations. Existing sessions continue until they expire or are revoked.

## Shared allocation authority (opt-in)

Backend can persist and manage SNI and Full Route leases for multiple DNS controllers. Apply migration `000104_shared_allocations` and keep `WRAPLINK_SHARED_ALLOCATIONS_ENABLED=false` until coordinated staging validation. See [shared allocation operations](docs/shared-allocations.md).

[Content protection Backend contract and rollout limits](docs/content-protection.md)

See [Mail Center setup and API](docs/mail-center.md) for the optional admin module.

See [Administrative access and migration 137](docs/admin-rbac.md) for the endpoint map, assignment API and rollout.

See the [financial architecture and rollout notes](docs/financial-architecture.md) for staging checks and limitations.

## Gaming DNS strategy

Apply migration 000138 before this backend. See [domain policy synchronization and rollback](docs/domain-resolution-e2e.md#gaming-strategy).

### Configuration factory reset

Access administrators can preview supported settings using
`GET /api/v1/admin/factory-reset?scope=all` and execute via
`POST /api/v1/admin/factory-reset` with `scope`, the preview's `fingerprint`,
current `password`, `confirmation: "FACTORY RESET"` and
`backupConfirmed: true`. Scope is `all`, `network`, `payment_methods` or
`email_marketing` (when the notification schema exists). POST is rate-limited,
verifies the live administrator role and password, rejects stale previews and
atomically stores before/after configuration snapshots in `factory_reset_audit`.
No user, billing, plan, security policy or infrastructure records are deleted.
Operators must create and verify a platform database backup before resetting.

See [session edge selection](docs/edge-affinity.md) for migration 149, API contracts, audit records, health controls and isolated load tests.

See [Administrative node lifecycle](docs/node-lifecycle.md) for permissions, failover and schema 152.

## Centralized provisioning

See the [Platform operator guide](https://github.com/Wraplink/platform/blob/main/docs/node-provisioning.md) before installing or upgrading. Preserve existing IDs and environment files. Stage existing DNS identities on schema 152 before Backend migration 153. New registrations on the upgraded Backend remain disabled while heartbeats and configuration sync continue. Complete controlled validation from Platform, then explicitly enable in Network administration or the wizard. Never store real environment files, private keys or inventory in Git.
