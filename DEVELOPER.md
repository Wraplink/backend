## Security
Generate a strong secret:
```shell
openssl rand -base64 64
```

export JWT_SECRET='YOUR_GENERATED_SECRET'

## Database
Apply schema migrations before starting the backend:

```shell
migrate \
  -path migrations \
  -database "$DATABASE_URL" \
  up
```

## Update database
```shell

set -a
source .env.local
set +a

migrate \
  -path migrations \
  -database "$DATABASE_URL" \
  up
```

## Shared allocation integration tests

Apply all migrations to a disposable PostgreSQL 17 database, then run:

```sh
TEST_DATABASE_URL="$DATABASE_URL" go test ./internal/dnsregistry -run '^TestShared(Route|SNI)LifecyclePostgres$' -count=1 -v
```

Never point these tests at production. The dedicated GitHub Actions workflow provisions a fresh database and applies migrations. See [shared allocation operations](docs/shared-allocations.md).
