# Development Guide

## 1. Prerequisites

| Tool | Version / note |
|---|---|
| Go | 1.27.5 (pinned in `go.mod`) |
| Docker | Engine with Compose v2 (Compose v2.24+ recommended for `env_file` long syntax) |
| GNU Make | Optional convenience; all targets map to direct commands |
| C compiler (`gcc`) | Needed only for `go test -race` on a native host; CI and the Docker command use Linux with gcc |
| `curl` or `wget` | For endpoint checks |

No global Go tools are required. No `migrate` CLI installation is required: migrations are embedded in the binary and exposed through `cmd/migrate`.

## 2. First local run

```sh
cp .env.example .env
# review .env and replace the change-me local credentials
docker compose up -d --build --wait
curl http://127.0.0.1:18080/health/live
curl http://127.0.0.1:18080/health/ready
```

On Windows PowerShell:

```powershell
Copy-Item .env.example .env
docker compose up -d --build --wait
curl.exe http://127.0.0.1:18080/health/live
```

Expected readiness data: `"status":"ready"` with `"postgres":"up"` and `"redis":"up"`.

If published ports are not relayed by your Docker provider, check from inside the network:

```sh
docker compose exec -T api wget -qO- http://127.0.0.1:8080/health/ready
```

Compose port bindings use `127.0.0.1`. `localhost` can resolve to IPv6 first on some systems while Docker publishes IPv4 loopback; use `127.0.0.1` in host URLs to avoid that ambiguity.

## 3. Day-to-day commands

| Task | Make | Direct |
|---|---|---|
| Format | `make fmt` | `gofmt -w cmd internal migrations` |
| Format check | `make fmt-check` | `gofmt -l .` (must print nothing) |
| Vet | `make vet` | `go vet ./...` |
| Unit tests | `make test` | `go test -count=1 ./...` |
| Race tests | `make test-race` | `go test -race -count=1 ./...` |
| Integration tests | `make test-integration` | start Postgres/Redis, set `TEST_*`, run `go test -race -count=1 ./...` |
| Build binaries | `make build` | `go build -o bin/api ./cmd/api`, `go build -o bin/migrate ./cmd/migrate` |
| Start stack | `make dev-up` | `docker compose up -d --build --wait` |
| Stop stack | `make dev-down` | `docker compose down` |
| Logs | `make dev-logs` | `docker compose logs -f --tail=100` |
| Apply migrations | `make migrate-up` | `docker compose run --rm migrate up` |
| Roll back one | `make migrate-down STEPS=1` | `docker compose run --rm migrate down -steps 1` |
| Current version | `make migrate-version` | `docker compose run --rm migrate version` |
| Quality gate | `make check` | formatting + vet + unit tests + build |

`make test-integration` creates `.env` from `.env.example` if missing, starts only `postgres` and `redis`, derives `TEST_DATABASE_URL` and `TEST_REDIS_URL` from `.env`, and runs the full suite with race and coverage. If passwords contain URL-reserved characters, override `TEST_DATABASE_URL` / `TEST_REDIS_URL` with properly percent-encoded values.

## 4. Running the Go binary directly

Docker Compose injects container-specific environment values. To run on the host:

```sh
set -a
. ./.env
set +a
go run ./cmd/api
```

PowerShell lacks the same `source` syntax; either run through Compose or set the variables from `.env` in the shell. The binary intentionally does not read `.env` itself, so production behavior never depends on a local dotenv file.

Default host ports from the template:

- API: `http://127.0.0.1:18080`
- PostgreSQL: `127.0.0.1:55432`
- Redis: `127.0.0.1:56379`

Inside Compose, the API uses `postgres:5432` and `redis:6379`, not the host ports.

## 5. Configuration rules

All configuration is environment-driven; see `.env.example` for every variable and default. Key rules enforced by `config.Load`:

- `APP_ENV` is `development`, `test`, `staging`, or `production`.
- `LOG_LEVEL` is `debug`, `info`, `warn`, or `error`.
- Ports are 1-65535; durations use Go syntax (`500ms`, `15s`, `1m`); booleans are `true`/`false`.
- `DATABASE_URL` takes precedence over discrete `DB_*` values. `REDIS_URL` takes precedence over `REDIS_*` values.
- Empty environment values fall back to defaults, except documented optional strings such as CORS origins/proxies.
- `HTTP_CORS_ALLOWED_ORIGINS` accepts exact origins only, comma-separated; wildcards and paths are startup errors.
- `HTTP_TRUSTED_PROXIES` accepts IPs and CIDRs only; leave empty unless a trusted reverse proxy overwrites forwarding headers.
- `APP_ENV=production` rejects discrete `DB_SSLMODE=disable` and `DB_AUTO_MIGRATE=true`.
- `HTTP_MAX_BODY_BYTES` must be between 1 and 10 MiB.
- `RATE_LIMIT_WINDOW` must be at least 1s; `RATE_LIMIT_REQUESTS` at least 1.

Logs never include config values wholesale, so passwords are not printed at startup.

## 6. Migrations workflow

1. Add paired files in `migrations/`, for example `000002_identity_core.up.sql` and `000002_identity_core.down.sql`.
2. Write a real down migration. Use `CASCADE` only when you can state exactly what it removes and tests prove it; prefer explicit drops.
3. Embedded files are picked up automatically at build time; no `go:generate` step is needed.
4. Apply with `make migrate-up` or `go run ./cmd/migrate up`; inspect with `make migrate-version`.
5. Test up, repeated up, down, and up again through the integration test or a new migration test.
6. Update [DATABASE.md](DATABASE.md), [ERD.md](ERD.md), and the owning module docs in the same change.

Production uses a dedicated migration job, not API auto-migration. `DB_AUTO_MIGRATE=true` is for local convenience only and rejected in production.

If a migration fails and the version is marked dirty:

1. Stop application rollout.
2. Read the database logs and inspect which statements committed. PostgreSQL DDL is transactional for most objects, but concurrent migration runs or non-transactional steps can complicate state.
3. Repair forward or restore according to the incident plan.
4. Never blindly force the version without understanding the schema.

## 7. Adding code in later phases

- **New endpoint:** add delivery handler -> application use case -> domain behavior. Register routes in `internal/app/router.go` (or a module route registrar invoked there). Map errors to `httpx.AppError`; use `httpx.DecodeAndValidateJSON` for JSON body requests.
- **New infrastructure:** define the interface at the application/domain boundary, implement it under the module's `infrastructure/`, and construct it in `internal/app`. `internal/platform` gets only genuinely cross-cutting capabilities.
- **New domain module:** include at least one complete vertical slice with migration, tests, authorization, and audit behavior. Do not create empty domain folders.
- **New background job/event:** add idempotency, retries, dead-letter handling, observability, and graceful shutdown before enabling it.
- **Money:** use integer minor units with explicit currency metadata; never floats. Financial writes follow the posting workflow in [ARCHITECTURE.md](ARCHITECTURE.md) and [DATABASE.md](DATABASE.md).
- **Logging:** never log credentials, tokens, OTPs, full identity/card numbers, KYC document content, or request bodies. Log IDs and safe metadata.
- **Errors:** extend stable codes through `httpx`; do not expose driver/decoder errors.
- **Middleware:** keep health probes exempt from rate limiting; add user/merchant dimensions after authentication without removing IP abuse protection.

## 8. Working with tests

- Unit tests need no services: `go test -count=1 ./...`. The live integration test logs a skip when `TEST_*` variables are absent.
- Real integration test names include `Integration` and require exclusive use of a database ending in `_test`.
- On Windows without `gcc`, `go test -race` fails with `-race requires cgo`; use the Linux container command in the README or CI.
- When adding tests for concurrent state, always assert final database state, not only returned HTTP codes.
- Avoid `time.Sleep` as a synchronization primitive in new tests; use channels or polling with deadlines. The shutdown tests use a short delay to let `Shutdown` begin before releasing the handler; they are deterministic in practice but should be kept simple.

## 9. Troubleshooting

| Symptom | Likely cause and fix |
|---|---|
| `invalid configuration: ... DB_PASSWORD is required` from Compose | `.env` missing or `POSTGRES_PASSWORD`/`REDIS_PASSWORD` not set. Run `cp .env.example .env` and edit. |
| Integration test fails `dial tcp [::1]:... connection refused` | Use `127.0.0.1` in `TEST_*` URLs; PostgreSQL/Redis bind IPv4 loopback |
| Integration test fails `database "nusantara_finance_test" does not exist` | PostgreSQL volume existed before init script. Create the database or reset local volumes with `docker compose down -v` only if disposable |
| `dial tcp 127.0.0.1:55432 connection refused` while containers show healthy | Docker provider not relaying published ports. Use a supported engine or run checks/tests on the Compose network (see README) |
| Compose build fails pulling `golang:1.27.5-alpine` | Network/registry access or mirror required; verify the tag is available in your registry and pin by digest for production |
| Migration job exited non-zero | `docker compose logs migrate`; fix SQL/config, do not start API manually around it |
| API unhealthy after startup | `docker compose logs api`; check DB/Redis credentials, `migrate` status, readiness |
| `gofmt -l .` lists files | Run `gofmt -w cmd internal migrations` |
| `go test -race` says cgo required | Install a C compiler or run in Linux Docker/CI |

## 10. Pull request checklist

- [ ] Scope matches a phase/vertical slice; no empty modules or placeholder endpoints.
- [ ] Domain rules are in domain/application layers; infrastructure is behind interfaces.
- [ ] Input validation, authorization, error mapping, and audit for sensitive actions are covered.
- [ ] Migration has a tested rollback and docs/ERD updated.
- [ ] Unit tests pass; integration/race tests pass for stateful behavior.
- [ ] `gofmt`, `go vet`, `go build ./...` are clean.
- [ ] No secrets, real PII, or sensitive logs.
- [ ] `TASKS.md` and ADRs updated for decisions and completed milestones.
