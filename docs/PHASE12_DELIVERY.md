# Phase 12 — Tracker Closure: Notification Delivery, Kafka Outbox Relay, Distroless & Next.js 16.5

**Date:** 2027-01-01
**Scope:** Remaining locally-executable items from `TASKS.md` (P2-03 delivery adapter, P11-09 local engineering items) plus reconciliation of the stale "planned" checklists duplicated from the original roadmap.

---

## 1. P2-03 — Password Reset Delivery Adapters

Previously the password-reset token path existed (Argon2id, lockout, one-use hashed token, session revocation) but the raw token had no delivery adapter, so users never received the reset link.

### Delivered

| Component | File | Notes |
| :--- | :--- | :--- |
| SMTP email transport | `internal/notification/email.go` | STARTTLS (port 587), implicit TLS (port 465), or `none` (non-production only). TLS 1.2 minimum, `smtp.PlainAuth` only with configured username/password, context-bounded dial/deadline, header-injection-safe message builder, RFC 5322 plain-text UTF-8. |
| SMS gateway adapter | `internal/notification/sms.go` | Generic HTTP `POST` JSON `{"to","sender","message"}` with `X-API-Key`; E.164 validation; 2xx required. Operator supplies the gateway URL/credentials — no vendor credentials are fabricated. |
| Password-reset notifier | `internal/notification/reset.go` | Builds `<NOTIFICATION_RESET_URL>?token=...`, preserves existing query params, sends Indonesian recovery email valid for 20 minutes. Production notifier never logs the token. `log` adapter is development/test-only (explicit `delivery=log-dev-only` warning). |
| Identity integration | `internal/identity/service.go`, `internal/identity/http.go`, `internal/app/app.go` | `StartPasswordReset` now loads the recipient email and hands the raw token to the configured notifier. Delivery failures wrap `ErrResetDelivery`; the HTTP handler logs them and still returns the same generic `202` so the endpoint cannot be used to enumerate registered emails. |
| Configuration & validation | `internal/platform/config/config.go`, `.env.example` | `NOTIFICATION_EMAIL_MODE`, SMTP host/port/user/password/from/TLS, `NOTIFICATION_RESET_URL`, `NOTIFICATION_DELIVERY_TIMEOUT`, SMS gateway variables. Production requires `smtp`, a valid `from`, and an `https` reset URL; `TLS=none` and the `log` adapter are rejected. |
| Deployment wiring | `deploy/k8s/base/deployment-api.yaml`, `deploy/k8s/base/external-secrets.yaml`, `deploy/helm/nusantara-finance/values.yaml` | Non-secret SMTP/reset settings added to env/values; SMTP username/password injected from Vault via External Secrets. Secret keys for identity were also aligned to the real environment variable names (`IDENTITY_JWT_SECRET`, `IDENTITY_TOKEN_PEPPER`, `IDENTITY_MFA_ENCRYPTION_KEY`). |

### Boundary / remaining limitation

- The SMS gateway adapter is implemented and unit-tested, but it is **not wired to password reset** because `identity.users` has no phone-number column. Wiring SMS to a business flow requires a verified-phone data model and is intentionally not fabricated here.
- Live SMTP/SMS provider credentials were not available and were not called. SMTP protocol behaviour was verified against a local fake SMTP relay; SMS against an `httptest` gateway.

---

## 2. P11-09 — Kafka Outbox Relay Worker

### Delivered

- **`cmd/outbox-relay`** — standalone worker binary. Loads validated config, opens PostgreSQL, builds the existing `txengine.Engine`, and ticks `PublishPendingOutbox` with a 30s per-batch timeout and graceful SIGINT/SIGTERM shutdown.
- **`internal/eventing/kafka.go`** — `txengine.EventSink` implementation backed by `github.com/twmb/franz-go/pkg/kgo`:
  - idempotent producer, `RequiredAcks(AllISRAcks)`, Snappy compression, stop-on-data-loss detection;
  - records keyed by `aggregate_id` to preserve per-aggregate ordering; value is the outbox payload;
  - headers: `event-id`, `event-type`, `aggregate-type`, `aggregate-id`, `outbox-id`, optional `outbox-headers`;
  - optional TLS (custom CA bundle for Strimzi cluster CA) and SASL `scram-sha-256`, `scram-sha-512`, or `plain` (plain rejected in production).
- **Retry bookkeeping unchanged:** `PublishPendingOutbox` still leases rows with `FOR UPDATE SKIP LOCKED`, commits before broker I/O, marks `PUBLISHED`, and applies quadratic backoff or `FAILED` after `OUTBOX_RELAY_MAX_ATTEMPTS`.
- **Deployment wiring:** `deploy/k8s/base/deployment-outbox-relay.yaml` (2 replicas, UID 65532, read-only rootfs, no ingress NetworkPolicy, only Postgres/Kafka/DNS egress, Strimzi CA secret mount, SCRAM-SHA-512 credentials from `nusantara-api-secrets`), added to `deploy/k8s/base/kustomization.yaml`; Helm template `templates/deployment-outbox-relay.yaml` controlled by `outboxRelay.*` values; Docker Compose `eventing` profile service; CI builds the third static binary.
- **Dockerfile** builds and ships `/app/outbox-relay`.

### Verified

- `internal/eventing/kafka_test.go` runs a real Kafka wire-protocol broker in-process via `pkg/kfake`: two events published and consumed, aggregate key and headers asserted; broker outage produces a publish error within the context deadline; validation errors covered.
- The relay process itself was started in the distroless image without `KAFKA_BROKERS` and correctly failed fast with a clear error. A live external Kafka cluster was not available in this environment.

---

## 3. P11-09 — Distroless Runtime Image

- Runtime stage changed from `alpine:3.23` to **`gcr.io/distroless/static-debian12:nonroot`** (no shell, no package manager, CA certificates + tzdata included).
- Final image: **28.8 MB**, `User=65532:65532`, contains `/app/api`, `/app/migrate`, `/app/outbox-relay`, writable seed dir `/app/var/private-kyc`.
- `cmd/api` gained a `healthcheck` subcommand (`GET http://127.0.0.1:$HTTP_PORT/health/live`, 2s timeout). Docker `HEALTHCHECK` is now `["CMD","/app/api","healthcheck"]`; Compose healthcheck updated accordingly (old `wget` is gone from the image).
- `deploy/k8s/base/deployment-api.yaml`: UID/GID/fsGroup `65532`; preStop `exec /bin/sh sleep` replaced by the native `lifecycle.preStop.sleep.seconds: 5` (distroless has no shell); `KYC_PRIVATE_OBJECT_ROOT=/tmp/private-kyc` added so the read-only rootfs with `/tmp` emptyDir works.
- Helm `deployment.yaml` and `migration-job.yaml` run as `65532`.

### Verified

- `docker compose up -d --build --wait`: `migrate` exited 0, API reached `healthy` via the binary healthcheck.
- `docker exec nusantara-finance-api-1 /app/api healthcheck` → exit 0.
- `docker run --entrypoint /bin/sh ...` → `stat /bin/sh: no such file or directory`.
- Live HTTP smoke on `http://127.0.0.1:18080`: register `201` → reset request `202` (unknown email also `202`) → development log adapter issued the link → reset complete `200` → login with new password `200`.
- `kubeconform -strict -ignore-missing-schemas deploy/k8s/base`: 22 resources / 9 files, **16 valid, 0 invalid, 0 errors, 6 skipped** (Strimzi/CloudNativePG/ExternalSecret CRDs absent from the default schema set).
- `helm lint` and `helm template`: 1 chart linted, 0 failed; rendered Deployment/Job/Service/HPA/PDB including the new relay Deployment.

---

## 4. P11-09 — Next.js `16.5.3` Upgrade

| Portal | next | eslint-config-next | lint | typecheck | build | `npm audit` |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| `apps/customer-portal` | 16.5.3 | 16.5.3 | PASS | PASS | PASS (13 pages) | 0 vulnerabilities |
| `apps/admin-portal` | 16.5.3 | 16.5.3 | PASS | PASS | PASS (19 pages) | 0 vulnerabilities |
| `apps/merchant-portal` | 16.5.3 | 16.5.3 | PASS | PASS | PASS (14 pages) | 0 vulnerabilities |

- Upgraded from Next.js `15.5.31`; React remains `19.0.0` (satisfies Next 16 peer range).
- `src/middleware.ts` renamed to `src/proxy.ts` with exported `proxy()` (Next.js 16 convention); build warning about deprecated middleware is gone.
- `next lint` was removed in Next.js 16, so each portal now uses ESLint 9 with `eslint-config-next@16.5.3` flat config (`eslint.config.mjs`) and `"lint": "eslint ."`.
- Next.js updated `tsconfig.json` (`jsx: react-jsx`, `.next/dev/types/**/*.ts` include) as required by the new version.
- CI `web-portals` job now runs `npm run lint` before typecheck and build.

---

## 4a. Phase 13 - Hasura GraphQL Layer

Delivered after Phase 12 (separate document, [HASURA.md](HASURA.md)): self-hosted Hasura `v2.51.11` with metadata format v3, Go webhook auth (`/internal/hasura/auth`), 12 Go-backed Actions (`/internal/hasura/actions`), outbox Event Trigger (`/internal/hasura/events`) with idempotent receipts in `platform.event_trigger_deliveries` (migration `000009`), generated metadata in `deploy/hasura/project` (58 SELECT-only tracked tables, 403 role permissions), Compose `hasura` profile, K8s/Helm Hasura Deployment + metadata Job + NetworkPolicies + ExternalSecret keys, CI metadata validation, and a local smoke test (29/29 checks). External gates (live cluster, Vault population, WAF route, dedicated Hasura DB role, staff tenant filters, pentest/UAT/regulatory approvals) remain open as listed in `docs/HASURA.md`.

## 4b. Phase 14 - Runtime Observability (Go instrumentation + local stack)

Delivered after Phase 13 (full reference: [OBSERVABILITY.md](OBSERVABILITY.md)):

- **Go runtime**: `internal/platform/metrics` (isolated Prometheus registry, HTTP RED middleware labelled by matched route, gRPC interceptors, ledger posting histogram, scrape-time outbox/ledger/pool gauges), `internal/platform/telemetry` (OTLP/gRPC exporter, W3C propagation, HTTP server spans, pgx `QueryTracer`, go-redis hook, Kafka producer span with `traceparent` injection, gRPC tracing/logging interceptors), `internal/platform/grpcsrv` (Health + reflection server, opt-in), `internal/platform/server/pprof.go` (dedicated admin listener, loopback enforced in production), `trace_id`/`span_id` in zerolog access logs. Config: `METRICS_*`, `PPROF_*`, `GRPC_*`, `OTEL_*` with validation.
- **Stack**: Compose `observability` profile (OTel Collector → Tempo/Prometheus/Loki, Prometheus with 13 alert rules, Grafana with provisioned datasources and 9-panel dashboard); K8s base `observability.yaml` + generated ConfigMaps + NetworkPolicy; Helm `observability` block/template with synced assets (`node deploy/scripts/sync-observability.mjs [--check]`); API/relay OTLP endpoint corrected to `http://otel-collector:4317`; API labels fixed so existing NetworkPolicies select the pods.
- **Performance tooling**: k6 script `deploy/scripts/load-test.js`, Go benchmarks for metrics/tracing middleware, live `/debug/pprof/` check.
- **Verified locally** (Compose): all four Prometheus targets `up`; rule group loaded with 13 rules; k6 30s run at 25 read req/s + 1 invalid login/s → 2 310 checks 100 % passed, `http_req_failed` 0 %, overall p95 ≈ 3.2 ms / p99 ≈ 5.4 ms; traces from `nusantara-finance-api` (HTTP server span with child pgx/Redis spans) found in Tempo; Grafana health `ok` with Prometheus/Tempo/Loki datasources and the dashboard; `/metrics` exposes real labelled series and business gauges; pprof admin endpoint returns 200; benchmarks recorded in `docs/OBSERVABILITY.md`.
- **Not claimed**: Alertmanager/notification routing, stdout log shipping into Loki (collector OTLP logs pipeline is wired but no emitter/shipper is deployed), business gRPC services, continuous profiling, 24h staging soak, live multi-AZ cluster validation, or any regulatory sign-off. These remain open/external gates.

---

## 5. Tracker Reconciliation

The bottom of `TASKS.md` contained three "planned" checklists copied from the original roadmap. Most entries were already delivered by Phases 6–11 but had never been checked off. `TASKS.md` now maps each entry to the delivering phase and keeps only genuinely outstanding work open:

| Remaining open item | Why it is still open |
| :--- | :--- |
| `P11-09` external pre-launch gate | Requires live multi-AZ Kubernetes deployment, 24h staging soak, multi-GB PITR drill, external penetration test, partner contracts and BI/OJK/PPATK authorization. None of these can be executed from this workstation and none are claimed as done. |
| Audit search/export API, notification center, administration UI | Append-only `audit.events` writer and audit/notification schema exist; the admin portal audit page is demo-fixture data. No audit search/export API or notification center was in Phases 1–11 and it was not fabricated in this pass. |
| Frontend component/E2E tests | Lint, strict typecheck, production build and audit pass for all three portals. No component or Playwright/Vitest E2E suite exists yet. |
| Live Vault/KMS integration | Application-level AES-GCM field encryption and ExternalSecret blueprints exist; a real Vault/KMS instance and key rotation ceremony remain part of the external pre-launch gate. |
| DAST / external penetration test | SAST (`govulncheck`), dependency audit and container scanning ran previously; DAST and third-party pentest require the deployed environment and external assessor. |

---

## 6. Environment / Honesty Notes

- Go toolchain is not installed on the Windows host; all Go checks ran in `golang:1.27.5-bookworm` against the Compose PostgreSQL 16 and Redis 7 services.
- The existing local `nusantara_finance` development database was reused by Compose; integration tests ran against the separate `nusantara_finance_test` database and cleaned it up.
- No production credentials, SMTP credentials, Kafka cluster, cloud account, or regulatory approval was available. Everything described as "verified" was executed locally and is reproducible from the commands in this document and `README.md`.
- Full verification result: `go vet ./cmd/... ./internal/...` clean and `go test -p 1 -race -count=1 ./cmd/... ./internal/...` passed all 17 packages with 0 failures and 0 data races. Patterns are scoped to `cmd`/`internal` because Go's `./...` walker also descends into `apps/*/node_modules` on a Windows bind mount, which is prohibitively slow; CI runs on a Linux checkout where this is not an issue.
