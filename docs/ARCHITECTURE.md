# Architecture

## 1. Purpose and scope

This document describes the **Phase 1 backend foundation** of Nusantara Finance and the architecture rules later phases must preserve. It distinguishes what is built and tested from what is planned.

Nusantara Finance is a financial technology platform, not a licensed bank or independently authorized payment institution. The architecture must integrate with licensed institutions and keep real-money capabilities disabled until legal, regulatory, operational, and partner approvals exist.

## 2. Architectural drivers

| Driver | Consequence for the design |
|---|---|
| Financial trust and auditability | Explicit boundaries, immutable financial records later, safe error handling now, traceable request IDs |
| National scale | Stateless API replicas, shared Redis limits, PostgreSQL pool tuning, schema boundaries that permit extraction |
| Security | Default deny CORS, no wildcard origins, explicit trusted proxies, minimal logs, non-root read-only containers, fail-closed limiter default |
| Maintainability | Modular monolith first, manual dependency injection, no empty domain modules, one obvious composition root |
| Operability | Liveness separated from readiness, graceful shutdown, structured JSON logs, migration job, deterministic startup |
| Delivery speed without shortcuts | Every Phase 1 tool and dependency is exercised by tests or the running Compose stack |

## 3. System context

```mermaid
flowchart TB
    subgraph Clients
        C[Customer web / mobile]
        A[Admin dashboard]
        M[Merchant portal]
        P[Partner systems]
    end

    subgraph Edge["Edge (production, not in Phase 1)"]
        LB[Load balancer / API gateway<br/>TLS, WAF, DDoS controls]
    end

    subgraph Backend["Nusantara Finance backend"]
        API[Go API replicas<br/>Gin, middleware, domain modules]
        MIG[Migration job<br/>go migrate up]
    end

    subgraph Data["Stateful services"]
        PG[(PostgreSQL<br/>15 domain schemas + platform)]
        RD[(Redis<br/>rate limits, later cache and locks)]
        KF[Kafka<br/>Phase 4+ outbox and events]
    end

    subgraph External["Licensed and authorized partners (future)"]
        BANK[Licensed banks]
        PAY[Payment providers / QR / virtual accounts]
        KYC[Identity and KYC providers]
    end

    C & A & M & P --> LB --> API
    API --> PG
    API --> RD
    MIG --> PG
    API -. planned .-> KF
    API -. provider adapters .-> BANK & PAY & KYC
```

In Phase 1 the Go API, PostgreSQL, Redis, migration job, and local edge-less Compose network exist. Kafka, external partner adapters, and the production edge are planned.

## 4. Module boundaries and dependency rule

The repository is a single Go module:

```text
cmd/api, cmd/migrate          entrypoints; parse config, call composition root
internal/app                  composition root, router, lifecycle
internal/platform/*           technical capabilities with no business rules
internal/<domain>             added only when a vertical slice is implemented
```

The required future domain modules are Identity, Customer, KYC, Account, Wallet, Ledger, Transaction, Transfer, Payment, Merchant, Lending, Savings Integration, Settlement, Reconciliation, Risk, Fraud, Compliance, Notification, Audit, Reporting, Administration, and Partner Integration.

Each real domain module will use:

```text
internal/<domain>/
  domain/           entities, value objects, domain services, repository interfaces
  application/      use cases, command/query handlers, transaction boundaries
  infrastructure/   PostgreSQL/Redis/Kafka/provider implementations of interfaces
  delivery/         HTTP/gRPC/consumer adapters, request mapping, response mapping
```

Rules:

1. **Dependency inversion:** delivery depends on application; application depends on domain; infrastructure implements interfaces owned inside the module.
2. **Domain purity:** domain code imports no Gin, pgx, Redis, Kafka, or generated transport types.
3. **No empty modules:** a module folder appears with its first working use case, migration, and tests. Phase 1 therefore has no domain folders.
4. **Composition at the edge:** only `internal/app` constructs concrete infrastructure and injects it. Hand-written constructor injection is used; a DI framework would add indirection without solving a current problem.
5. **Shared technical packages are not a dumping ground:** `internal/platform` contains only cross-cutting capabilities. Business rules stay in their domain.

## 5. Request pipeline

```mermaid
flowchart LR
    REQ[Request] --> RID[Request ID]
    RID --> LOG[Request logger]
    LOG --> REC[Panic recovery]
    REC --> SEC[Security headers]
    SEC --> CORS[CORS exact origins]
    CORS -->|preflight| OPT[204 or 403]
    CORS --> ROUTE[Gin router]
    ROUTE -->|health routes| HL[Liveness / readiness]
    ROUTE -->|/api/v1| RL[Rate limit]
    RL --> H[Handler]
    H --> ENV[Success or error envelope]
```

Order is deliberate:

- **Request ID first** so every later log and response carries correlation. Incoming IDs are accepted only if they match a strict safe pattern; otherwise a UUID is generated. This prevents log injection and unbounded keys.
- **Request logger second** installs a request-scoped Zerolog logger. It logs only method, path, status, duration, response size, and request ID. Query strings, headers, bodies, tokens, and user identifiers are not logged.
- **Recovery third** converts panics to a generic `500`. It logs panic type and stack, not the panic value. Handler code must finish building a response before writing it; already-written partial responses cannot be replaced.
- **Security headers fourth** apply to every response, including 404, 405, and panic responses. HSTS is added only in production.
- **CORS before rate limiting and routing** means rejected origins and browser preflights do not consume API rate-limit quota. Only exact configured `http`/`https` origins are allowed; wildcards are rejected at configuration load.
- **Rate limiting only on `/api/v1`** keeps orchestration probes independent of Redis. Health endpoints never consume user quota.

## 6. HTTP and error model

- Unknown routes return `404 NOT_FOUND`; known paths with wrong methods return `405 METHOD_NOT_ALLOWED`. Gin's default redirects and HTML debug output are disabled.
- Every JSON response has either `data` or `error`, plus `meta.requestId` and `meta.timestamp`.
- Client-safe errors are represented by `httpx.AppError`. Unknown errors become `500 INTERNAL_ERROR`; causes stay in server logs.
- JSON binding (`httpx.DecodeAndValidateJSON`) enforces a media type of `application/json` or `+json`, a configurable byte limit, exactly one JSON value, no unknown fields, and validator tags. Validation failures return sorted field details, never raw decoder errors.
- The body-size limit is applied with `http.MaxBytesReader`; `Content-Length` is an early rejection only, not the enforcement mechanism.

## 7. Configuration and startup

`internal/platform/config.Load` reads the process environment, validates every value, and returns all errors together. Passwords are never included in validation messages. Postgres URLs constructed from discrete fields are safely escaped, including special characters in passwords.

Startup sequence:

1. Load and validate config.
2. Build JSON logger.
3. If `DB_AUTO_MIGRATE=true`, apply embedded migrations and fail on error or dirty state. This flag is rejected when `APP_ENV=production`.
4. Open PostgreSQL pool and ping within the startup timeout.
5. Open Redis client and ping within the startup timeout.
6. Build the health checker and Redis limiter.
7. Build the Gin router and middleware chain.
8. Bind the TCP listener and start serving.

If a dependency fails to connect, the process exits non-zero and closes anything already opened. There is no half-ready process accepting traffic. Compose and Kubernetes should start the API only after migrations and dependency readiness succeed.

## 8. Health model

| Endpoint | Meaning | Behavior |
|---|---|---|
| `GET /health/live` | Process and HTTP stack are alive | Always `200` while the server can answer; does not touch dependencies |
| `GET /health/ready` | Dependencies required to serve business traffic are available | Concurrent PostgreSQL and Redis pings, each bounded by `HEALTH_CHECK_TIMEOUT`; `200` only if all are `up`, otherwise `503` |

Readiness returns only `up`/`down`; underlying driver errors are never exposed. Probes are concurrent, so total time is bounded by the timeout rather than the sum of dependency timeouts. A panic inside a probe is treated as `down`.

Liveness must not depend on PostgreSQL or Redis, otherwise a dependency outage causes a restart storm without repairing the dependency.

## 9. Rate limiting

The limiter is a fixed-window counter in Redis:

- A Lua script atomically increments the counter key, sets an expiry when the window starts, and repairs a missing expiry. No read-then-write race exists.
- The key is `RATE_LIMIT_KEY_PREFIX + hex(SHA-256(subject))`; client IPs are not stored in Redis keys.
- Phase 1 subject is `ip:<client address>`. The address comes from `ClientIP`, which only honors forwarding headers from configured `HTTP_TRUSTED_PROXIES`. With no proxies configured, Gin uses the direct peer address.
- Responses include `X-RateLimit-Limit`, `X-RateLimit-Remaining`, and `X-RateLimit-Reset` (Unix seconds). Rejections return `429 RATE_LIMITED` with `Retry-After` and `retryAfterSeconds`.
- On Redis failure, `RATE_LIMIT_FAIL_CLOSED=true` (default) returns `503 SERVICE_UNAVAILABLE`; `false` logs a warning and allows the request. The choice is explicit and environment-controlled.

Trade-off: a fixed window permits a burst across a window boundary. It is simple, memory-light, and sufficient for Phase 1 abuse protection. If later traffic requires smoother shaping, replace the limiter implementation with a sliding window or token bucket without changing middleware callers.

## 10. Persistence and schema boundaries

PostgreSQL is the system of record. Migration `000001_foundation_schemas` creates the schema boundaries below; it creates no domain tables.

| Schema | Owning concern |
|---|---|
| `platform` | Cross-cutting records such as outbox and idempotency support when the financial core needs them |
| `identity` | Users, roles, permissions, sessions, devices |
| `customers` | Customer profiles, addresses, KYC records, consents |
| `accounts` | Accounts, wallets, limits, holders |
| `ledger` | Chart of accounts, ledger accounts, journals, entries, balance projections |
| `transactions` | Transactions, transfers, idempotency records |
| `payments` | Payment orders, providers, callbacks, virtual accounts, QR payments |
| `merchants` | Merchant tenants, users, merchant transactions |
| `lending` | Loan applications, loans, installments, repayments |
| `settlement` | Settlement batches and items |
| `reconciliation` | Reconciliation runs and items |
| `risk` | Risk events, cases, rules |
| `compliance` | Screening cases and suspicious activity reports |
| `audit` | Append-only audit logs |
| `notifications` | Notification delivery logs |
| `administration` | Administrative configuration and maker-checker records |

The migration is intentionally restricted on rollback: `DROP SCHEMA` without `CASCADE`. If a later migration leaves tables behind, the foundation rollback fails instead of silently deleting them.

PostgreSQL connection settings are explicit: max/min connections, max lifetime, max idle time, connect timeout. Redis settings are explicit: connect/read/write timeouts and optional TLS. Pool and client lifecycle belong to `internal/platform/database` and `internal/platform/redis`; later repositories receive narrow interfaces, not global clients.

## 11. Shutdown model

```mermaid
sequenceDiagram
    participant OS as OS signal
    participant Main as cmd/api
    participant Server as platform/server
    participant App as internal/app
    participant DB as PostgreSQL/Redis
    OS->>Main: SIGINT or SIGTERM
    Main->>Server: cancel context
    Server->>Server: stop accepting, wait for in-flight requests
    alt completed before timeout
        Server-->>Main: nil
    else shutdown timeout elapsed
        Server->>Server: force close connections
        Server-->>Main: shutdown error
    end
    Main->>App: Close()
    App->>DB: close Redis, then PostgreSQL pool
```

`server.Run` owns the listener lifecycle and graceful drain. `App.Close` is idempotent. Main exits non-zero if graceful shutdown times out or cleanup fails, so orchestration can surface a bad termination.

## 12. Observability and security posture

The Go API and outbox relay now ship runtime observability (details and exact metric names in [OBSERVABILITY.md](OBSERVABILITY.md)):

- **Prometheus metrics** at `GET /metrics` on the API port: HTTP RED metrics labelled by matched route, gRPC server metrics, ledger posting latency, and scrape-time gauges for outbox backlog, unbalanced journals and PostgreSQL pool usage. The registry is per-process (no global state) and can be disabled with `METRICS_ENABLED=false`.
- **OpenTelemetry tracing** over OTLP/gRPC, enabled only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. Spans cover HTTP/gRPC server requests, pgx statements (parented only, SQL text never attached), Redis commands and Kafka outbox publishes; W3C `traceparent` is extracted inbound and injected into Kafka headers.
- **Structured logs** (zerolog JSON) correlate with traces through `trace_id`/`span_id` on every HTTP and gRPC access log line.
- **gRPC listener (opt-in)** with standard Health and reflection services and tracing/metrics/logging interceptors; there are no business RPC services yet.
- **pprof admin listener (opt-in)** on a separate port, restricted to loopback when `APP_ENV=production`.
- **Alerting and dashboards**: 13 Prometheus rules and a 9-panel Grafana dashboard are provisioned by the Compose `observability` profile and the K8s/Helm observability stack.

Not provided: Alertmanager notification routing, application stdout log shipping into Loki, a continuous profiler, and any production soak/live-cluster validation. Those are operational/external gates, not implied by the manifests.

Security controls actually present are listed in [SECURITY.md](SECURITY.md). Important properties:

- Containers run as UID/GID `10001`, read-only root filesystem, all Linux capabilities dropped, `no-new-privileges`.
- PostgreSQL and Redis are bound to loopback in Compose and are never publicly exposed.
- Production rejects `DB_AUTO_MIGRATE=true` and `DB_SSLMODE=disable` for discrete database settings.
- Redis and PostgreSQL passwords are required by Compose; `.env` is gitignored.
- Error responses never include driver errors, SQL, or stack traces.

## 13. Planned evolution

1. **Phase 2 Identity and Customer:** OIDC-style authentication through a maintained provider or carefully scoped identity module, Argon2id if local credentials are ever justified, short-lived tokens, refresh rotation and revocation, MFA, devices, sessions, RBAC, maker-checker policies, customer/KYC vertical slices.
2. **Phase 3 Financial Core:** double-entry ledger, minor-unit money type, idempotency, atomic posting, balance projection, transactional outbox, reconciliation hooks. Authorization and audit are prerequisites for posting endpoints.
3. **Phase 4 Payments:** provider interfaces plus sandbox adapters, QR, virtual accounts, bills, merchant operations, state machines, timeouts, unknown/pending states, compensating actions.
4. **Phase 5 Operations:** settlement, reconciliation, risk/fraud, compliance, reporting, case management.
5. **Phase 6 Applications:** Flutter, Next.js customer portal, admin dashboard, merchant portal.
6. **Platform track:** OpenTelemetry, Prometheus/Grafana/Loki, Kafka when outbox volume or decoupling justifies it, Kubernetes/Helm, Vault/KMS, backups and restore drills.

Microservice extraction happens only when a module has a justified independent scaling, ownership, or release need, and only after its transactional boundaries are proven.

## 14. Decisions and trade-offs

See [ADR/README.md](ADR/README.md). The main Phase 1 choices are:

- Modular monolith with manual DI over early microservices or a DI container.
- Embedded migrations executed by a dedicated binary/job, disabled in production API startup.
- Redis fixed-window limiter with fail-closed default over in-memory limiting or a complex quota service.
- Explicit response envelopes and centralized error conversion over ad hoc handler JSON.

Known Phase 1 limitations are recorded in the README and [TASKS.md](../TASKS.md); they are scheduled work, not implicit claims of completeness.
