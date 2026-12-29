# Testing Strategy

## 1. Principles

1. **Verify behavior, not just status codes.** Financial and stateful tests assert actual PostgreSQL and Redis state.
2. **High-risk logic is tested at the lowest reliable layer, then end to end.** Ledger invariants and concurrency belong in database-backed integration tests; handlers are not trusted as proof.
3. **Failures should be reproducible.** Tests create their own data, use unique keys, and do not depend on execution order.
4. **Only dedicated test databases.** Destructive migration tests refuse any database name not ending in `_test`.
5. **A skipped test is not a passed test.** CI sets integration variables; local `go test ./...` without them reports a skip, and `make test-integration` runs the live suite.
6. **Race detector for shared state.** CI and the integration target run `go test -race`.

## 2. Test layers

| Layer | Purpose | Phase 1 coverage | Later phases |
|---|---|---|---|
| Unit | Pure logic, config, validation, error mapping, policy rules | Config defaults/overrides/validation; logger levels; JSON binding and validation; error envelopes; rate-limit Lua logic with miniredis; health checker concurrency/timeouts/panics; server lifecycle | Domain entities, money/currency arithmetic, ledger balance validation, transaction state machines, RBAC policy decisions, risk reasons |
| Middleware/HTTP | Real Gin router and middleware chain with `httptest` | Request ID sanitization, security headers, HSTS, CORS, rate-limit headers/429, fail-closed/open, 404/405, panic recovery, readiness | Auth middleware, permission denied, IDOR responses, idempotency header behavior, cursor pagination |
| Integration | Real PostgreSQL and Redis, migrations, pools, handlers | Migration up/no-op/version/down/up; 16 schemas; real readiness; concurrent pool use; Redis rate limiting; key hashing; dependency loss | Identity provider adapter, KYC workflow, ledger posting, outbox delivery, provider sandbox adapters, settlement/reconciliation |
| Invariant | Database-level financial guarantees | Not applicable yet (no financial tables) | Debit equals credit, no negative unauthorized balance, no duplicate journal, immutable posted journal, correct reversal, reconciliation balance |
| Concurrency | Races between simultaneous operations | Redis limiter atomicity with 60 goroutines; PostgreSQL/Redis pool use under race detector | Simultaneous withdrawals/transfers, duplicate requests, row-lock behavior, balance locking, double posting, outbox relay races |
| Security | Abuse cases, not only happy paths | Origin denial, spoofable forwarded IP ignored unless trusted, malformed JSON, payload limits, panic/error leakage checks, production config guards | Auth bypass, broken access control, IDOR, privilege escalation, SQL injection, XSS, CSRF where applicable, rate limiting, token replay, webhook replay |
| End-to-end | User/business journeys across components | Compose build, migration job, API healthy, in-network probes | Registration, login/MFA, KYC, account creation, internal transfer, payment, merchant settlement |
| Performance | Capacity and degradation behavior | Not yet | Load, stress, spike, and soak profiles with measured latency/error/SLO thresholds |
| Contract | API matches published contract | OpenAPI covers Phase 1 routes; handler tests assert envelopes/headers | Automated schema/contract tests in CI for every endpoint and event version |

## 3. Phase 1 test inventory

| Package | Main checks |
|---|---|
| `internal/platform/config` | Defaults, environment overrides, URL precedence, password escaping, invalid values, production guards |
| `internal/platform/logger` | Level filtering, JSON fields, invalid levels |
| `internal/platform/httpx` | Success/error envelope, validation details, malformed/unknown/trailing JSON, body limits, content type, hidden internal errors, no overwrite after write |
| `internal/platform/ratelimit` | Allowed/rejected sequence, headers data, hashed keys, window reset, subject isolation, 60-goroutine atomic limit, invalid inputs |
| `internal/platform/health` | Concurrent probes, timeout, error, panic, nil probe, nil checker |
| `internal/platform/server` | In-flight request completes on graceful shutdown; forced close on timeout; serve error; invalid args |
| `internal/app` (unit/router) | Dependency validation, liveness, production HSTS, request ID valid/invalid, readiness up/down and liveness independence, 404/405, API metadata and rate limits, limiter fail modes, CORS, panic recovery/log redaction |
| `internal/app` (integration) | Real migration lifecycle and schema set, real readiness, concurrent pool queries/pings, real Redis rate limit, hashed key, readiness degraded after PostgreSQL closes while liveness stays 200 |

## 4. Commands

```sh
# Fast local suite; live integration test skips unless TEST_* URLs are set
go test -count=1 ./...

# Race-enabled standard suite (Linux/macOS or Windows with gcc)
go test -race -count=1 ./...

# Live integration, starting local PostgreSQL/Redis first
make test-integration

# Local quality gate
make check
```

Integration environment:

```sh
TEST_DATABASE_URL='postgres://nusantara:change-me-local-postgres@127.0.0.1:55432/nusantara_finance_test?sslmode=disable'
TEST_REDIS_URL='redis://:change-me-local-redis@127.0.0.1:56379/0'
```

The test database is created by `deploy/postgres/init/001-create-test-database.sql` on first PostgreSQL volume initialization. The integration test resets migrations to zero, runs up twice, checks version and schemas, rolls back to zero, checks schemas are gone, then re-applies and tests the running application. Cleanup rolls back test migrations when possible.

## 5. Test data and isolation

- Use synthetic data only. Never copy customer data, production credentials, or real KYC documents into tests.
- Integration tests generate a unique rate-limit key prefix per run so parallel runs or leftover keys do not collide.
- Redis limiter tests use a per-test miniredis instance.
- PostgreSQL integration tests require exclusive use of the `_test` database because they reset migrations.
- Tests must not contact real payment, bank, KYC, or notification providers. Future provider adapters use sandbox endpoints or local fakes.

## 6. CI gates

The GitHub Actions workflow runs four jobs:

1. **Quality:** gofmt check, `go vet`, race-enabled unit tests with coverage artifact, static binary builds.
2. **Integration:** PostgreSQL 16 and Redis 7 service containers; race-enabled full suite with live `TEST_*` URLs and coverage artifact.
3. **Security:** `govulncheck ./...` on reachable vulnerabilities.
4. **Container:** production Dockerfile build after quality passes.

A pull request is not release-ready if any job fails. Branch protection should require these checks once the repository is hosted on GitHub.

## 7. Required Phase 2+ test design

### Identity, Customer, KYC

- Registration, login, MFA challenge/verify, refresh rotation, reuse detection, logout/revocation, session/device listing, expired token, wrong audience/issuer.
- RBAC allow/deny per permission; IDOR and cross-tenant/branch attempts; role escalation; self-approval attempts; revoked permission takes effect immediately.
- KYC state transitions, document upload validation/scanning status, consent versioning, audit event creation.
- Never seed default admin passwords; test users are created within tests and removed with the test environment.

### Financial core (Phase 3)

All of these must check database state, not just HTTP:

- Every posted journal has at least two entries and debit equals credit per currency.
- IDR uses integer rupiah; multi-currency uses each currency's defined minor-unit precision; mismatched currency in a journal is rejected.
- Concurrent withdrawals/transfers from the same account cannot overspend; verify final ledger balance and projection.
- Duplicate idempotency key returns the original outcome and creates no second journal or balance change.
- A forced failure at each posting step rolls back the entire transaction (no orphan transaction, journal, entries, projection update, or outbox event).
- Posted journals/entries reject update/delete at the database level; reversal creates opposite entries linked to the original.
- Transaction limits and authorization are enforced inside the posting transaction.
- Outbox events are written in the posting transaction; relay is at-least-once; consumers are idempotent; duplicates and DLQ behavior are tested.
- External timeouts preserve `PENDING`/`UNKNOWN`; reconciliation resolves against provider records.

### Performance and resilience

Define measurable SLOs before testing. Include load, stress, spike, and soak profiles; verify connection pool saturation behavior, limiter overhead, graceful shutdown under traffic, database failover/restore drills, and Redis outage fail-closed behavior. Performance tests run in a production-like environment and are not replaced by microbenchmarks.

## 8. Reporting

Test results are reported as counts and commands actually executed, including environment caveats. A skipped integration test, unexecuted race suite, or failed host port check is reported explicitly, never folded into a pass claim.
