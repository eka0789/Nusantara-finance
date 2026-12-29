# Product Requirements Document (Phase 1)

## 1. Document control

| Item | Value |
|---|---|
| Product | Nusantara Finance |
| Phase | Phase 1: Backend Foundation |
| Market | Indonesia; architecture designed for national scale |
| Status | Phase 1 implemented and verified; Phase 2 prepared, not started |
| Business boundary | Financial technology platform, not a licensed bank or independently authorized payment institution |

This PRD covers Phase 1. The long-term product vision is summarized so foundation decisions are understandable, but later-phase features are not claimed as delivered.

## 2. Problem and vision

Financial services for Indonesian customers, UMKM, merchants, and enterprises are spread across disconnected apps and institutions. The long-term vision is a unified financial ecosystem spanning onboarding, KYC, accounts, wallets, transfers, payments, merchant collection, disbursement, settlement, reconciliation, lending workflows, savings integrations, fraud/AML controls, reporting, and enterprise administration.

That vision requires a trustworthy foundation before any money movement logic. Phase 1 delivers the operational backbone: a secure, observable, testable Go service with validated configuration, PostgreSQL, Redis, migrations, consistent HTTP behavior, and deployable local infrastructure.

## 3. Phase 1 goals

| ID | Goal | Success signal |
|---|---|---|
| G1 | Runnable Go backend | `go build ./...` and Compose image build succeed; API starts and serves probes |
| G2 | Safe configuration | Invalid env values fail fast with clear aggregate errors; production auto-migration and plaintext discrete DB settings are rejected |
| G3 | Reliable dependencies | PostgreSQL pool and Redis client connect with explicit timeouts and pool limits |
| G4 | Controlled schema evolution | Embedded migrations apply, are idempotent, roll back, and report version/dirty state |
| G5 | Consistent and safe HTTP layer | Request IDs, logs, recovery, security headers, exact CORS, validation, rate limiting, and error envelopes are tested |
| G6 | Operable service | Liveness/readiness, graceful shutdown, structured logs, non-root image, Compose healthchecks, migration job |
| G7 | Repeatable quality | Unit, middleware, concurrency, migration, and live integration tests pass locally and in CI |

## 4. Scope

### In scope for Phase 1

- Go module and Clean Architecture-compatible package layout.
- Gin server with explicit timeouts.
- Environment configuration and validation.
- Structured Zerolog JSON logging.
- PostgreSQL 16 connection pooling through pgx.
- Redis 7 client.
- Versioned SQL migrations via golang-migrate, embedded into binaries.
- Migration CLI (`up`, `down`, `version`) and Compose migration job.
- Manual dependency injection through a composition root.
- Request ID, access logging, panic recovery, security headers, CORS, and rate limiting middleware.
- Standard response envelopes and centralized error handling.
- JSON request binding, size limits, unknown-field rejection, trailing-data rejection, and struct validation.
- Liveness and readiness endpoints.
- Graceful shutdown with in-flight draining and timeout.
- Multi-stage non-root Dockerfile.
- Docker Compose local environment with PostgreSQL, Redis, migration job, and API.
- Make targets and GitHub Actions CI.
- Unit and integration tests, including real database and Redis state checks.

### Out of scope for Phase 1

- Real-money transactions, licensed banking, payment services, or production partner credentials.
- Authentication, MFA, sessions, RBAC enforcement, customer/KYC workflows.
- Financial tables, ledger engine, accounting rules, transaction state machines, outbox, Kafka.
- Lending, savings, settlement, reconciliation, fraud, AML, reporting features.
- Next.js and Flutter applications.
- Production Kubernetes/Helm manifests, WAF/DDoS configuration, Vault/KMS, OpenTelemetry, Prometheus, Grafana, Loki.
- Production deployment authorization.

## 5. Users and stakeholders

| Stakeholder | Phase 1 need |
|---|---|
| Engineers | Clear module boundaries, local environment, tests, migration workflow |
| Security and compliance | Safe defaults, audit-ready logs, explicit boundaries, no real-money claims |
| Operations/SRE | Probes, graceful shutdown, structured logs, deterministic startup and migration job |
| Product and business | A verified foundation that can accept Phase 2 vertical slices without rework |
| Future customers, merchants, partners | No direct Phase 1 interaction beyond planned API contracts |

## 6. Functional requirements and acceptance

| ID | Requirement | Acceptance |
|---|---|---|
| FR-01 | Load configuration from environment and validate all values | Unit tests cover defaults, overrides, URL parsing, and invalid values |
| FR-02 | Connect to PostgreSQL and Redis | Startup fails non-zero if either is unavailable; readiness reports each |
| FR-03 | Provide migrations | `up` creates 16 schemas; repeated `up` is a no-op; `down` removes them; dirty state is reported |
| FR-04 | Serve liveness | `GET /health/live` returns `200` without touching dependencies |
| FR-05 | Serve readiness | `GET /health/ready` returns `200` only if PostgreSQL and Redis are up; otherwise `503` with safe `up`/`down` checks |
| FR-06 | Correlate requests | Every response has `X-Request-ID` and matching `meta.requestId`; malformed caller IDs are replaced |
| FR-07 | Emit structured logs | Each request produces one JSON access log with ID, method, path, status, duration, and response size |
| FR-08 | Recover from panics | Response is generic `500 INTERNAL_ERROR`; panic value is absent from response and logs; stack is logged |
| FR-09 | Apply security headers | Every response includes nosniff, frame denial, no-referrer, CSP, permissions, COOP/CORP, no-store; HSTS in production |
| FR-10 | Enforce CORS | Only exact configured origins allowed; preflights succeed with `204`; disallowed origins get `403`; wildcard config is rejected |
| FR-11 | Limit request rate | `/api/v1` is limited by shared Redis counter; rejections are `429` with `Retry-After`; probes are exempt |
| FR-12 | Fail safely when limiter is down | Default returns `503` without leaking Redis details; fail-open is explicit configuration |
| FR-13 | Validate JSON input | Non-JSON media types `415`, oversized bodies `413`, malformed/unknown/trailing data `400`, field errors structured |
| FR-14 | Return consistent errors | 404, 405, 429, 503, and 500 use the error envelope and stable codes; internal details are hidden |
| FR-15 | Shut down gracefully | Cancellation stops new accepts, finishes in-flight requests within timeout, force-closes on expiry, then releases pools |
| FR-16 | Package and run | Compose stack builds, migrates, and reaches healthy API state; API runs as UID 10001 |
| FR-17 | Automate quality | CI checks formatting, vet, race tests, build, integration against services, vulnerability scan, and image build |

## 7. Non-functional requirements

| Area | Phase 1 target |
|---|---|
| Security | OWASP-aligned defaults relevant to a foundation; no secrets in code; least-privilege containers; safe errors and logs |
| Performance | Readiness probes bounded by `HEALTH_CHECK_TIMEOUT`; limiter uses one atomic Redis script call; HTTP server has explicit read/write/idle timeouts |
| Scalability | Stateless API; shared Redis rate limits; PostgreSQL pool limits; schema boundaries for later extraction |
| Reliability | Fail-fast startup; dependency readiness; graceful shutdown; migration version/dirty reporting |
| Observability | JSON logs, correlation IDs, rate-limit headers, probe results; metrics/traces scheduled later |
| Maintainability | No empty modules; no unused infrastructure; small packages; tests next to implementation |
| Portability | Go binaries run on Linux containers; no CGO requirement for production binaries; local Compose on Docker Desktop/Linux |
| Compliance | Explicit non-bank boundary; no real-money processing; logs avoid sensitive payloads |

## 8. Assumptions

1. Production TLS and WAF/DDoS protection terminate at a trusted edge not yet provisioned in this repository.
2. Production secrets come from a managed secret store; Compose passwords are local-only placeholders.
3. Redis is dedicated to the platform or uses key prefixes; in production it requires authentication and private networking.
4. PostgreSQL 16+ is available, and the migration role owns the target schemas.
5. The first business release will start with Identity, Customer, and KYC; financial posting cannot ship before authentication, authorization, audit, and ledger invariants exist.
6. Kubernetes/Helm packaging is deferred until deployment requirements for the target cluster are known; inventing cluster-specific manifests in Phase 1 would be unverified configuration.

## 9. Risks and mitigations

| Risk | Impact | Mitigation in Phase 1 | Later action |
|---|---|---|---|
| Real-money features mistaken for approved services | Legal/regulatory harm | Explicit boundary in README, PRD, docs; no money features present | Approval gate before any real-money enablement |
| IP-only rate limiting bypassed via botnets or penalizes NAT users | Abuse/customer friction | Trusted proxies config; Redis shared counters; hashed keys | Add user/merchant limits after authentication |
| Redis outage blocks API under fail-closed default | Availability | Separate liveness; explicit fail-open option; 503 safe response | Redis HA, alerting, runbook |
| Migration rollback can hide destructive mistakes | Data loss | `DROP SCHEMA` without `CASCADE`; CLI refuses production down without flag; no prod auto-migrate | Expand/contract policy, backups, migration review |
| Docker port mapping unavailable on a particular provider | Developer confusion | In-container smoke commands documented | Use supported local Docker engine or platform port forwarding |
| First domain slice ignores boundaries | Architectural drift | Documented dependency rule and module structure | Review checklist for Phase 2 PRs |

## 10. Phase 1 definition of done

A requirement is done only if code exists, tests exercise it, formatting/vet pass, the binary builds, live integration tests pass, the Compose stack reaches healthy state, and documentation matches actual behavior. The final state and any environment-specific unchecked item are recorded in [TASKS.md](../TASKS.md) and the engineering report.

## 11. Phase 2 preview

Phase 2 is **Identity, Customer, and KYC** on top of this foundation: authentication with a maintained OIDC-compatible approach, MFA, sessions and devices, refresh rotation/revocation, RBAC permission model with maker-checker foundations, customer profile, KYC submissions/documents/status, consent, audit events, and the first protected vertical slice. Phase 2 must not begin with financial ledger tables before identity and authorization controls are verified.
