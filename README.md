# Nusantara Finance

Production-oriented backend foundation for **Nusantara Finance**, a planned national financial technology platform for Indonesia.

> **Business boundary:** Nusantara Finance is a financial technology platform, **not a licensed bank or payment institution**. Real-money services stay disabled until the required legal, regulatory, operational, and partner approvals exist. This repository currently contains no real-money functionality.

## Phase 1 and Phase 2 status

Phase 1, the **Backend Foundation**, is implemented and verified. It is a runnable Go service, not a mock or a scaffold-only repository.

| Area | Delivered |
|---|---|
| Web server | Gin HTTP server with timeouts, graceful shutdown, and no default debug logger |
| Configuration | Typed environment configuration with validation and safe URL escaping |
| Data stores | PostgreSQL via `pgxpool`; Redis via `go-redis`; startup connectivity checks |
| Migrations | Embedded `golang-migrate` migrations, CLI, and Compose migration job |
| Logging | Structured JSON logs with request correlation IDs and no body/header logging |
| Middleware | Request ID, access log, panic recovery, security headers, CORS, distributed rate limiting |
| API responses | Consistent success/error envelopes, stable error codes, safe 404/405/500 handling |
| Validation | JSON-only request decoding, size limit, unknown-field and trailing-data rejection, struct validation |
| Probes | `GET /health/live` and `GET /health/ready` with PostgreSQL and Redis checks |
| Rate limiting | Redis-backed fixed window, atomic Lua script, hashed client keys, fail-closed default |
| Packaging | Multi-stage non-root Dockerfile, Docker Compose, Make targets, GitHub Actions CI |
| Tests | Unit, middleware, concurrency, migration up/down/up, and live PostgreSQL/Redis integration tests |

**Not in Phase 1:** authentication, users, customer/KYC flows, accounts, ledger, payments, Kafka, OpenTelemetry, Next.js, Flutter, or Kubernetes/Helm manifests. See [DEVELOPMENT_ROADMAP.md](docs/DEVELOPMENT_ROADMAP.md).

Phase 2 now includes the IAM foundation: Argon2id local passwords, optional verified OIDC ID-token login with one-use nonce, HS256 access tokens, rotating opaque refresh tokens with reuse revocation, server-checked sessions, TOTP MFA, device/session revocation, tenant-scoped RBAC, maker-checker role/permission changes, and append-only security audit events. See [IDENTITY_API.md](docs/IDENTITY_API.md). Password reset token generation is implemented, but email/SMS delivery is not configured, so recovery instructions are not yet operational. Email verification, recovery codes, and full OAuth authorization-code flow remain follow-up items.

## Architecture at a glance

```mermaid
flowchart LR
    Client[Customer, admin, or partner client] --> Edge[Load balancer / API gateway<br/>planned TLS and WAF]
    Edge --> API["Go API<br/>Gin + platform middleware"]
    API --> PG[(PostgreSQL 16)]
    API --> RD[(Redis 7)]
    API --> IAM[Identity and access]
    IAM --> PG
    API -. "Later outbox" .-> KF[Kafka]
    API -. "Phase 2+ telemetry" .-> OT[OpenTelemetry]
```

The backend is a **modular monolith first**. Phase 1 owns only `internal/platform` and the `internal/app` composition root. Domain packages such as `internal/identity`, `internal/ledger`, and `internal/payments` are added with their first real vertical slice, never as empty folders. The dependency rule is `delivery -> application -> domain`; domain code must not import Gin, PostgreSQL, Redis, or Kafka.

Read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for request flow, component boundaries, startup/shutdown, and failure behavior.

## Quick start

Requirements: Docker Engine with Docker Compose v2. Optional local tooling: Go 1.27.5 and GNU Make.

```sh
cp .env.example .env
docker compose up -d --build --wait
curl http://127.0.0.1:18080/health/live
curl http://127.0.0.1:18080/health/ready
curl http://127.0.0.1:18080/api/v1
```

On Windows PowerShell, use `Copy-Item .env.example .env` and `Invoke-RestMethod` or `curl.exe`.

The Compose stack:

1. Starts PostgreSQL 16 and Redis 7 on **loopback-only** ports `55432` and `56379`.
2. Runs the one-shot `migrate` service, which applies embedded migrations.
3. Starts the non-root, read-only API container, reachable on loopback port `18080`.
4. Waits for the API readiness healthcheck.

If a published host port is already in use, change `API_PORT`, `POSTGRES_PORT`, or `REDIS_PORT` in `.env`. Replace every local password before sharing a database or exposing a port beyond loopback.

If this machine's Docker provider does not relay published ports to the host, verify the running stack from inside the network:

```sh
docker compose exec -T api wget -qO- http://127.0.0.1:8080/health/ready
```

Stop the stack without deleting data:

```sh
docker compose down
```

`docker compose down -v` deletes local database and Redis volumes. Use it only when you intend to reset local state.

## API

| Method | Path | Purpose | Rate limited |
|---|---|---|---|
| `GET` | `/health/live` | Process liveness; always `200` while HTTP works | No |
| `GET` | `/health/ready` | PostgreSQL and Redis readiness; `200` or `503` | No |
| `GET` | `/api/v1` | Service build metadata | Yes |

Every response includes `X-Request-ID` and a `meta.requestId` / UTC timestamp. Send a well-formed `X-Request-ID` (`A-Z`, `a-z`, `0-9`, `.`, `_`, `:`, `-`; up to 64 characters) to correlate calls, or let the API generate a UUID.

Successful response:

```json
{
  "data": { "status": "ok", "service": "nusantara-finance-api", "version": "dev" },
  "meta": { "requestId": "f3e1c9d2-....", "timestamp": "2026-12-29T04:23:08Z" }
}
```

Error response:

```json
{
  "error": { "code": "NOT_FOUND", "message": "The requested resource was not found." },
  "meta": { "requestId": "f3e1c9d2-....", "timestamp": "2026-12-29T04:23:08Z" }
}
```

See [docs/API_SPECIFICATION.md](docs/API_SPECIFICATION.md) and [docs/openapi.yaml](docs/openapi.yaml).

## Local development

The module uses Go **1.27.5** and the current maintained versions resolved in `go.mod` / `go.sum`: Gin 1.13, pgx 5.14, go-redis 9.24, golang-migrate 4.20, Zerolog 1.35, and validator 10.30.

With Make and a `.env` file present:

```sh
make test                 # unit tests; live integration test skips without TEST_* URLs
make test-integration     # starts Postgres/Redis, runs all tests with -race
make check                # gofmt check, go vet, unit tests, local binaries
make build                # bin/api and bin/migrate
make dev-up               # rebuild and start the full Compose stack
make dev-logs             # follow logs
make migrate-version      # show the applied migration version
```

Without Make:

```sh
go mod download
gofmt -l .
go vet ./...
go test -count=1 ./...
go build ./...
go run ./cmd/api
```

Running the API directly on the host requires exporting the variables from `.env`; the binary does not silently load `.env`. Docker Compose injects container-specific service names and credentials.

### Integration tests

Integration tests need a **dedicated test database whose name ends in `_test`**. The test refuses to run against any other database because it rolls migrations back and forward.

```sh
docker compose up -d --wait postgres redis
export TEST_DATABASE_URL='postgres://nusantara:change-me-local-postgres@127.0.0.1:55432/nusantara_finance_test?sslmode=disable'
export TEST_REDIS_URL='redis://:change-me-local-redis@127.0.0.1:56379/0'
go test -race -count=1 ./...
```

The Compose init script creates `nusantara_finance_test` only when the PostgreSQL volume is first created. If the volume predates that script, run `docker compose down -v` on a disposable local environment or create the database manually.

The race detector requires CGO and a C compiler. On Windows without `gcc`, run it in Linux (CI does this) or in Docker:

```sh
docker run --rm --network nusantara-finance_default \
  -e TEST_DATABASE_URL='postgres://nusantara:change-me-local-postgres@postgres:5432/nusantara_finance_test?sslmode=disable' \
  -e TEST_REDIS_URL='redis://:change-me-local-redis@redis:6379/0' \
  -v "$PWD:/src" -w /src golang:1.27.5-bookworm \
  sh -c 'go test -race -count=1 ./...'
```

## Project layout

```text
.
|-- cmd/
|   |-- api/                  # API process entrypoint
|   `-- migrate/              # migration CLI: up, down, version
|-- deploy/postgres/init/     # local test-database bootstrap
|-- docs/                     # architecture, product, security, testing, ADRs, OpenAPI
|-- internal/
|   |-- app/                  # composition root, router, wiring, integration tests
|   `-- platform/
|       |-- buildinfo/        # version metadata via -ldflags
|       |-- config/           # typed environment configuration
|       |-- database/         # pgxpool lifecycle
|       |-- health/           # liveness/readiness probes
|       |-- httpx/            # envelopes, errors, JSON binding, validation
|       |-- logger/           # Zerolog setup
|       |-- middleware/       # request ID, logs, recovery, headers, CORS, rate limit
|       |-- migrations/       # embedded golang-migrate runner
|       |-- ratelimit/        # Redis-backed limiter
|       |-- redis/            # go-redis lifecycle
|       `-- server/           # HTTP server and graceful shutdown
|-- migrations/               # versioned SQL, embedded into binaries
|-- .env.example
|-- Dockerfile
|-- docker-compose.yml
|-- Makefile
`-- go.mod
```

## Documentation

- [Product requirements](docs/PRD.md)
- [Architecture](docs/ARCHITECTURE.md)
- [Development guide](docs/DEVELOPMENT.md)
- [Database design and conventions](docs/DATABASE.md)
- [Planned ERD](docs/ERD.md)
- [API specification](docs/API_SPECIFICATION.md) and [OpenAPI](docs/openapi.yaml)
- [Security](docs/SECURITY.md)
- [RBAC design (Phase 2+)](docs/RBAC.md)
- [Testing strategy](docs/TESTING_STRATEGY.md)
- [Deployment](docs/DEPLOYMENT.md)
- [Roadmap](docs/DEVELOPMENT_ROADMAP.md)
- [Architecture decision records](docs/ADR/README.md)
- [Implementation plan](IMPLEMENTATION_PLAN.md) and [task tracker](TASKS.md)

## Engineering notes and current limitations

- **No authentication yet.** `/api/v1` exposes only service metadata; protected business routes begin in Phase 2.
- **Rate limiting is per client IP in Phase 1.** Later authenticated routes should add user/merchant dimensions while keeping IP protection on unauthenticated endpoints.
- **Rate limiter fail-closed default.** If Redis is unavailable, `/api/v1` returns `503` rather than silently dropping protection. Operators can opt into fail-open via `RATE_LIMIT_FAIL_CLOSED=false`.
- **No in-process TLS.** Production terminates TLS at a trusted ingress/load balancer and forwards only from trusted proxies. HSTS is emitted only when `APP_ENV=production`.
- **No Kafka or OpenTelemetry wiring yet.** They belong to the financial core and operational phases; adding idle clients now would create unverified moving parts.
- **No domain tables yet.** Migration `000001` establishes 15 domain schema boundaries plus `platform` (16 schemas total). Table DDL, indexes, retention, seed data, and fixtures arrive with the owning vertical slices.
- **Kubernetes/Helm manifests are not delivered in Phase 1.** Compose is the working local environment; [DEPLOYMENT.md](docs/DEPLOYMENT.md) defines the deployment contract the Phase 2+ manifests must satisfy.
