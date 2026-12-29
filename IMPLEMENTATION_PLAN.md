# Phase 1 Implementation Plan

## 1. Objective

Deliver a real, runnable, maintainable backend foundation for Nusantara Finance that passes formatting, vetting, unit tests, live PostgreSQL/Redis integration tests, race checks, and a Compose healthcheck before Phase 2 begins.

## 2. Work breakdown and verification map

| ID | Work item | Primary files | Verification |
|---|---|---|---|
| P1-01 | Repository inspection | Project created under `coding/nusantara-finance`; no existing Nusantara repo overwritten | Workspace listing |
| P1-02 | Go module and current dependencies | `go.mod`, `go.sum` | `go mod tidy`, `go build ./...` |
| P1-03 | Typed environment config and validation | `internal/platform/config` | `TestLoadDefaults`, overrides, URL precedence, invalid cases, production guards |
| P1-04 | Structured Zerolog logger | `internal/platform/logger` | Level and JSON tests |
| P1-05 | PostgreSQL pool with pgx | `internal/platform/database` | Live integration pool use, readiness degradation after close |
| P1-06 | Redis client | `internal/platform/redis` | Live integration pings, limiter |
| P1-07 | Embedded migrations and CLI | `migrations/`, `internal/platform/migrations`, `cmd/migrate` | Live migration lifecycle test; Compose migrate job |
| P1-08 | Standard HTTP envelope, safe error model | `internal/platform/httpx/response.go`, `errors.go`, `request.go` | Error redaction and envelope tests |
| P1-09 | JSON binding and request validation | `internal/platform/httpx/binder.go` | Valid/invalid, malformed, unknown, trailing, type, 413, 415 tests |
| P1-10 | Request ID and request logging | `internal/platform/middleware/request_id.go`, `request_logger.go` | Preserve/replace ID tests; panic log and access log checks |
| P1-11 | Panic recovery | `internal/platform/middleware/recovery.go` | Panic envelope, no value leak in body/log |
| P1-12 | Security headers and exact CORS | `internal/platform/middleware/security_headers.go`, `cors.go` | Header matrix, HSTS env, allowed/disallowed origins, preflight |
| P1-13 | Redis fixed-window rate limiter | `internal/platform/ratelimit`, `middleware/rate_limit.go` | Miniredis sequence/reset/isolation/60-goroutine atomicity; router 429/503; live Redis |
| P1-14 | Liveness/readiness probes | `internal/platform/health` | Concurrent probe, timeout/error/panic, healthy/degraded/closed DB tests |
| P1-15 | Graceful HTTP server | `internal/platform/server`, `cmd/api/main.go` | In-flight completion test, forced-close timeout test, serve error |
| P1-16 | Dependency injection/composition root | `internal/app` | Router tests, live app startup/close |
| P1-17 | Docker image and Compose stack | `Dockerfile`, `docker-compose.yml`, `deploy/postgres/init` | `docker compose build/up --wait`, migration log, probes, UID 10001, healthcheck |
| P1-18 | Makefile and environment template | `Makefile`, `.env.example`, `.gitignore`, `.dockerignore` | Targets reviewed; config template used by Compose |
| P1-19 | GitHub Actions CI | `.github/workflows/ci.yml` | Workflow syntax review; jobs mirror locally executed commands |
| P1-20 | Documentation set | `README.md`, `docs/**`, this plan, `TASKS.md` | Cross-check names, ports, endpoints, limitations, and verified results |
| P1-21 | Final quality gate and report | See `TASKS.md` verification log | gofmt, vet, unit, race, integration, build, Compose, report |

## 3. Key design choices

- **Modular monolith first, manual constructor injection:** no DI framework or microservices overhead yet (ADR 0001).
- **Embedded migrations, separate job:** API never auto-migrates in production; Compose waits for `migrate` success (ADR 0001).
- **Redis fixed-window limiter:** one Lua call, hashed subject keys, fail-closed default (ADR 0002).
- **Envelope and middleware order:** traceable, safe errors and preflights/probes outside quota (ADR 0003).
- **No empty domain modules:** Phase 1 package structure is `cmd`, `internal/app`, `internal/platform`; domains arrive with vertical slices.

## 4. Test execution plan

1. `gofmt -l .` (must be empty) and `gofmt -w cmd internal migrations`.
2. `go vet ./...`.
3. `go test -count=1 ./...` (unit; live integration skips without env).
4. `go test -race -count=1 ./...` in Linux Go container on Compose network with real PostgreSQL/Redis (native Windows lacks gcc).
5. `CGO_ENABLED=0 go build` for `api` and `migrate`; `go build ./...`.
6. `docker compose build`, `docker compose up -d --wait`, inspect migration log, in-container liveness/readiness, UID, API logs.
7. Optional static analysis: `go vet`, `govulncheck` via Linux container or host Go.
8. Record exact commands, counts, and any environment caveat in `TASKS.md`.

## 5. Risks and controls during implementation

| Risk | Control |
|---|---|
| Accidentally touching another project's PostgreSQL/Redis | Dedicated Compose project name `nusantara-finance`, unique ports `55432`, `56379`, `18080` |
| Integration test running against a real database | Test database name must end in `_test`, checked before any destructive action |
| Docker provider does not relay published ports | Use Compose-network tests and in-container `wget` checks; report host port limitation honestly |
| Race detector unavailable natively | Run Linux Go container with gcc on Compose network |
| Migration leaves dirty state after a test failure | Test reports dirty state; local test DB can be reset by recreating only Nusantara volumes |
| Overbuilding beyond Phase 1 | Defer Kafka, auth, ledger, K8s/Helm, telemetry until their phases; document planned contract |

## 6. Phase 2 readiness checklist

- [x] Foundation API builds and runs in Compose.
- [x] Safe configuration, logs, errors, middleware, probes, migration workflow.
- [x] Verified live PostgreSQL/Redis and graceful shutdown.
- [ ] ADR for identity approach to be written at start of Phase 2.
- [x] Phase 2 scope and exit gates documented in roadmap/PRD/RBAC.
- [ ] Phase 2 implementation begins in a new work item after Phase 1 report acceptance.
