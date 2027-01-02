# Nusantara Finance

[![Go](https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white)](https://www.postgresql.org/)
[![Redis](https://img.shields.io/badge/Redis-7-DC382D?logo=redis&logoColor=white)](https://redis.io/)
[![Next.js](https://img.shields.io/badge/Next.js-16.5-000000?logo=next.js&logoColor=white)](https://nextjs.org/)
[![Flutter](https://img.shields.io/badge/Flutter-Mobile-02569B?logo=flutter&logoColor=white)](https://flutter.dev/)
[![Kubernetes](https://img.shields.io/badge/Kubernetes-Helm%20%26%20Kustomize-326CE5?logo=kubernetes&logoColor=white)](deploy/k8s/)

**Nusantara Finance** is a full-stack, production-oriented financial technology platform engineered for Indonesia's digital finance ecosystem. It combines a double-entry Go financial core backed by PostgreSQL 16 and Redis 7, three dedicated Next.js 16.5 web portals (**Customer Portal**, **Enterprise Admin**, and **Merchant Portal**), a **Flutter** mobile application, and Kubernetes/Helm/CI-CD production infrastructure blueprints.

> **Regulatory & Business Boundary Notice:**  
> Nusantara Finance is a financial technology software platform, **not a licensed bank or payment institution**. All external payment rails (BI-FAST, QRIS, virtual accounts, disbursements) and KYC providers run exclusively against sandbox/mock adapters. **Real-money operations remain strictly disabled** until independent third-party penetration testing, approved partner contracts, and formal Bank Indonesia (PJP/BI-FAST/QRIS), OJK, and PPATK regulatory authorizations are obtained.

---

## Application Showcase

### Web Application Ecosystem (Next.js 16.5 + TypeScript + Tailwind CSS)

#### 1. Customer Portal (`apps/customer-portal`)
Self-service digital banking portal featuring ledger-derived balances, accounts, wallets, validated internal transfers with confirmation dialogs, bill/QR payments, searchable statements, profile, and security settings.

![Nusantara Finance Customer Portal](docs/screenshots/web-customer-portal.png)

#### 2. Enterprise Admin Portal (`apps/admin-portal`)
Role-based operations and compliance console with server-side RBAC enforcement, executive ledger integrity monitoring, customer & KYC review queues, transaction monitoring, merchant operations, maker-checker settlement, reconciliation, risk/AML cases, RBAC management, and audit logs.

![Nusantara Finance Enterprise Admin Portal](docs/screenshots/web-admin-portal.png)

#### 3. Merchant Portal (`apps/merchant-portal`)
Merchant operations dashboard covering collection & settlement wallet parity (CoA `2300` / `2100`), MDR payment collection, QR management, transaction tracking, settlement schedules, disbursements, hashed API credentials, webhooks, and financial reports.

![Nusantara Finance Merchant Portal](docs/screenshots/web-merchant-portal.png)

---

### Mobile Application (Flutter — Clean Architecture + Riverpod + GoRouter)

20-screen Indonesian fintech mobile experience (`apps/mobile`) featuring Navy (`#0B1F3A`), Gold (`#C9A227`), and White branding, biometric authentication, offline-safe UX, single-flight 401 token refresh, integer minor-unit formatting, and mandatory backend-confirmed financial action sheets.

| Home Dashboard | Transfer Funds | Sign In & Biometrics |
| :---: | :---: | :---: |
| ![Mobile Home Dashboard](docs/screenshots/mobile-home.png) | ![Mobile Transfer Funds](docs/screenshots/mobile-transfer.png) | ![Mobile Sign In](docs/screenshots/mobile-login.png) |

---

## Platform Architecture

```mermaid
flowchart TB
    subgraph Clients["Client Applications"]
        MOB["Flutter Mobile App<br/>(20 Screens, Riverpod, GoRouter)"]
        WEB_C["Customer Portal<br/>(Next.js 16 :3001)"]
        WEB_A["Enterprise Admin<br/>(Next.js 16 :3002)"]
        WEB_M["Merchant Portal<br/>(Next.js 16 :3003)"]
    end

    subgraph Edge["Edge & Security Layer"]
        WAF["WAF Ingress (TLS 1.3 + OWASP CRS)<br/>Global Redis Rate Limiting & Security Headers"]
    end

    subgraph Core["Go Modular Monolith API (:18080)"]
        IAM["Identity & Access<br/>(Argon2id, HS256 JWT, TOTP MFA, RBAC)"]
        KYC["Customer & KYC<br/>(AES-GCM PII, Signed Uploads)"]
        FIN["Financial Core & Double-Entry Ledger<br/>(Integer Money, Row Locks, Reversals)"]
        TXE["Transaction & Transfer Engine<br/>(9-State Machine, Fees, Outbox Relay)"]
        PAY["Payments & Partner Integration<br/>(QR, VA, Bills, Disbursements, Webhooks)"]
        MRC["Merchant, Settlement & Reconciliation<br/>(Maker-Checker, Statement Matching)"]
        RSK["Risk & Compliance<br/>(Deterministic Rules, Policy-Constrained AI, AML/SAR)"]
    end

    subgraph Data["Data & Observability"]
        PG[("PostgreSQL 16<br/>(Financial Source of Truth,<br/>Immutable Ledger Triggers, PITR)")]
        RD[("Redis 7<br/>(Rate Limiting & Cache Only)")]
        KF["Kafka HA<br/>(Transactional Outbox Events)"]
        OT["OpenTelemetry / Prometheus / Grafana / Loki"]
    end

    Clients --> Edge --> Core
    Core --> PG
    Core --> RD
    TXE -. "Lease-based Outbox" .-> KF
    Core -. "Traces / Metrics / Logs" .-> OT
```

---

## Core Capabilities Delivered (Phases 1–12 + Autonomous Audit)

| Phase | Domain / Milestone | Key Engineering Highlights |
| :---: | :--- | :--- |
| **1** | **Backend Foundation** | Go 1.27.5 Gin HTTP server, typed config validation, Zerolog JSON logging, `pgxpool` with statement/lock timeouts, Redis client, embedded `golang-migrate`, graceful shutdown, `/health/live` & `/health/ready`. |
| **2–3** | **Identity, RBAC, Customer & KYC** | Argon2id password hashing, HS256 JWT + live session checks, rotating refresh tokens with reuse revocation, constant-time TOTP MFA with lockout, tenant-scoped RBAC, maker-checker approvals, AES-GCM encrypted PII, and private KYC document storage. |
| **4** | **Financial Core & Double-Entry Ledger** | Integer minor-unit money (`internal/money`), currency precision, Chart of Accounts, balanced double-entry journals enforced by deferred PostgreSQL triggers, immutable posted journals, deterministic UUID-ordered `FOR UPDATE` locks, zero Redis financial state, reversal-only corrections, and concurrency tests (100 simultaneous debits). |
| **5** | **Transaction & Transfer Engine** | Explicit 9-state machine (`CREATED` → `COMPLETED`/`REVERSED`/`UNKNOWN`), 128-bit overflow-safe fee calculation (`FIXED`/`BPS`/`HYBRID`), maker-checker authorization, `REPEATABLE READ` statements, and decoupled lease-based transactional outbox publisher. |
| **6** | **Payment & Partner Integration** | Provider-independent interfaces (`QR`, `VA`, `Disbursement`, `BankTransfer`), production-approval guard, sandbox mock provider, constant-time HMAC-SHA256 webhooks with `±5m` replay window, two-phase debit-before-refund, `UNKNOWN` timeout/ambiguous-error safety, and delayed inbound reconciliation. |
| **7** | **Merchant Operations & Reconciliation** | Tenant-isolated merchant onboarding, CoA `2300`/`2100` wallets, MDR collection, immutable maker-checker settlement batches verified against `ledger.journal_entries`, and automated statement reconciliation detecting duplicates, mismatches, missing, and delayed transactions. |
| **8** | **Risk & Compliance** | Explainable deterministic risk rules (velocity, structuring, watchlist), strictly policy-constrained advisory AI (`ai_bypass_blocked = true`), immutable risk decisions & SHA-256 case evidence, AML screening, and versioned regulatory SAR reporting adapters. |
| **9** | **Nusantara Finance Mobile (Flutter)** | Feature-first Clean Architecture, 20 screens, single-flight 401 refresh, biometric startup lock, HTTPS release guard, allowlisted deep links, offline-safe UX, and 6/6 automated widget & journey tests. |
| **10** | **Web Application Ecosystem (Next.js 16.5)** | Three standalone portals with HMAC-SHA256 signed `HttpOnly` session cookies, CSRF `Origin`/`Sec-Fetch-Site` protection, server-side RBAC `proxy.ts` (Next.js 16 replacement for `middleware.ts`), full HTTP security headers (`HSTS`, `CSP`, `X-Frame-Options: DENY`), ESLint 9 flat config, and clearly labeled demo fixtures. |
| **11** | **Production Engineering & Audit** | Multi-stage **distroless** Go image (`28.8 MB`, UID 65532, no shell, binary self-healthcheck), Kubernetes (`dev`/`staging`/`prod` overlays, NetworkPolicies, Pod Security `restricted`, HPA, PDB, ExternalSecrets, CloudNativePG HA + WAL PITR, Redis HA, Strimzi Kafka HA), Helm charts, GitHub Actions CI/CD with atomic rollback, Prometheus/OTel/Grafana, DR runbook, and 6 independent audit reports (`docs/audit/`). |
| **12** | **Notification Delivery & Kafka Outbox Relay (P2-03, P11-09 local scope)** | Password-reset email delivery via configurable SMTP relay (STARTTLS/implicit TLS, production-required), generic HTTP SMS gateway adapter, `cmd/outbox-relay` Kafka worker using idempotent `franz-go` producer with TLS + SCRAM-SHA-256/512, retry/FAILED bookkeeping retained in PostgreSQL, and kfake broker integration tests. |
| **13** | **Hasura GraphQL Layer (v2.51.11, metadata v3)** | Self-hosted Hasura read model over PostgreSQL: 58 SELECT-only tracked tables, 403 row/column-scoped role permissions, 12 Go-backed Actions, outbox Event Trigger with idempotent delivery receipts (migration 000009), webhook auth with live session checks and server-validated `X-Hasura-Role`, generated metadata project + apply job, Compose profile, K8s/Helm manifests, smoke test, CI validation, and V2->V3 metadata migration guide ([docs/HASURA.md](docs/HASURA.md)). |
| **14** | **Observability (runtime, not just blueprint)** | Prometheus `/metrics` with HTTP RED + gRPC + ledger posting latency + scrape-time outbox/ledger/pool gauges; OpenTelemetry OTLP/gRPC tracing across HTTP, pgx, Redis, Kafka publish and HTTP->gRPC log correlation (`trace_id`); opt-in gRPC health/reflection server and loopback-safe pprof admin listener; Compose `observability` profile (Collector, Tempo, Loki, Prometheus with 13 rules, provisioned Grafana dashboard), K8s/Helm stack + NetworkPolicies, k6 load script, Go benchmarks ([docs/OBSERVABILITY.md](docs/OBSERVABILITY.md)). Alertmanager routing, stdout log shipping, 24h soak, and live-cluster validation remain external gates. |

---

## Quick Start

### Prerequisites
- **Docker Engine** with **Docker Compose v2**
- **Node.js 20+** & **npm 10+** (for running the Next.js web portals locally)
- Optional: **Go 1.27.5**, **Flutter 3.24+**, **GNU Make**

### 1. Start the Backend API, PostgreSQL 16 & Redis 7
```sh
cp .env.example .env
docker compose up -d --build --wait

# Verify liveness, readiness, and build metadata
curl http://127.0.0.1:18080/health/live
curl http://127.0.0.1:18080/health/ready
curl http://127.0.0.1:18080/api/v1

# Optional: start the Hasura GraphQL layer (profile "hasura", port 18081)
docker compose --profile hasura up -d --build --wait
node deploy/hasura/smoke-test.mjs
```

See [docs/HASURA.md](docs/HASURA.md) for the GraphQL layer, permissions, Actions, Event Trigger, secrets, and Kubernetes/Helm deployment.

### 1a. Observability stack (optional Compose profile)
```sh
# Prometheus metrics are always served at /metrics on the API port.
curl http://127.0.0.1:18080/metrics

# Full stack: OTel Collector, Tempo, Loki, Prometheus (13 rules), Grafana (dashboard provisioned)
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4317 docker compose --profile observability up -d --build --wait
# Grafana http://127.0.0.1:13000 (GRAFANA_ADMIN_USER / GRAFANA_ADMIN_PASSWORD from .env),
# Prometheus http://127.0.0.1:19090, Tempo http://127.0.0.1:13200,
# pprof http://127.0.0.1:16060/debug/pprof/, gRPC health 127.0.0.1:19091

# k6 load test against the Compose API
docker run --rm --network nusantara-finance_default -v "${PWD}/deploy/scripts:/scripts:ro" \
  -e BASE_URL=http://api:8080 grafana/k6 run /scripts/load-test.js
```
See [docs/OBSERVABILITY.md](docs/OBSERVABILITY.md) for the metric contract, trace shape, configuration, verification results, and what is explicitly **not** included (Alertmanager routing, stdout log shipping, 24h soak).

### 2. Run the Next.js Web Portals
```sh
# Customer Portal (http://127.0.0.1:3001)
npm --prefix apps/customer-portal install && npm --prefix apps/customer-portal run dev

# Enterprise Admin Portal (http://127.0.0.1:3002)
npm --prefix apps/admin-portal install && npm --prefix apps/admin-portal run dev

# Merchant Portal (http://127.0.0.1:3003)
npm --prefix apps/merchant-portal install && npm --prefix apps/merchant-portal run dev
```

### 3. Run the Flutter Mobile App
```sh
cd apps/mobile
flutter pub get
flutter run --dart-define=API_BASE_URL=http://10.0.2.2:18080
```

---

## Verification & Quality Assurance

All core backend, frontend, mobile, and disaster recovery verification suites are continuously runnable locally:

```sh
# Full Go vet, build, race detector & PostgreSQL/Redis integration suite (all 15 packages)
docker run --rm --network nusantara-finance_default \
  -v "$PWD:/src" -w /src \
  -e TEST_DATABASE_URL='postgres://nusantara:change-me-local-postgres@postgres:5432/nusantara_finance_test?sslmode=disable' \
  -e TEST_REDIS_URL='redis://:change-me-local-redis@redis:6379/0' \
  golang:1.27.5-bookworm \
  sh -c 'go vet ./... && go build ./... && go test -p 1 -race -count=1 ./...'

# Local Load / Stress / Soak Financial Benchmarks (with double-entry invariant verification)
RUN_PERF_TESTS=1 go test -count=1 -v -run TestPerformanceLoadStressSoak ./internal/financial

# Lint, typecheck, audit & production builds for all 3 Next.js 16 portals
for app in customer-portal admin-portal merchant-portal; do
  npm --prefix apps/$app run lint && npm --prefix apps/$app run typecheck && npm --prefix apps/$app run build
done

# Flutter static analysis & critical user journey tests
cd apps/mobile && flutter analyze && flutter test

# Fail-closed PostgreSQL backup & 5-invariant restoration drill
cat deploy/scripts/pg-backup-restore-test.sh | docker exec -i nusantara-finance-postgres-1 sh
```

> **Benchmark Scope Note:** Local single-node Docker benchmarks (LOAD: 120.5 TPS / p99 228.95 ms; STRESS: 104.6 TPS / p99 1.20 s; SOAK: 106.2 TPS / p99 428.06 ms; 0.00% error rate; 0 invariant violations) verify correctness under contention and identify hot-account locking bottlenecks — they **do not** establish national-scale production capacity. See [docs/audit/PERFORMANCE_AUDIT.md](docs/audit/PERFORMANCE_AUDIT.md) and [docs/PRODUCTION_READINESS_REPORT.md](docs/PRODUCTION_READINESS_REPORT.md).

---

## Repository Structure

```text
.
├── apps/
│   ├── customer-portal/      # Next.js 16.5 Customer Web Portal (:3001)
│   ├── admin-portal/         # Next.js 16.5 Enterprise Admin Portal (:3002)
│   ├── merchant-portal/      # Next.js 16.5 Merchant Portal (:3003)
│   └── mobile/               # Flutter Mobile App (20 screens, Clean Architecture)
├── cmd/
│   ├── api/                  # Go API entrypoint (+ `/app/api healthcheck` for distroless)
│   ├── migrate/              # Embedded SQL migration CLI
│   └── outbox-relay/         # Kafka transactional-outbox relay worker (P11-09)
├── deploy/
│   ├── docker/               # Reusable multi-stage Next.js Dockerfile
│   ├── helm/                 # Helm chart (values, staging, prod, migration hook)
│   ├── k8s/                  # Kustomize base & dev/staging/prod overlays
│   ├── observability/        # Prometheus SLO alerts, OTel collector, Grafana dashboard
│   └── scripts/              # Fail-closed PostgreSQL backup & restore drill
├── docs/
│   ├── audit/                # Independent Engineering Audit Reports (6 reports)
│   ├── screenshots/          # Web & Mobile UI screenshots
│   └── ...                   # Architecture, ERD, OpenAPI, Security, DR, Readiness
├── internal/
│   ├── app/                  # Composition root, router, E2E integration tests
│   ├── identity/             # IAM, JWT, MFA, RBAC, maker-checker approvals, reset flow
│   ├── notification/         # SMTP email + HTTP SMS gateway + reset-link notifier
│   ├── eventing/             # Kafka outbox sink (franz-go, TLS/SASL, kfake tests)
│   ├── customer/             # Encrypted PII profiles, consents, KYC workflows
│   ├── financial/            # Accounts, wallets, double-entry ledger, concurrency tests
│   ├── txengine/             # 9-state transfer engine, fees, decoupled outbox relay
│   ├── payments/             # Provider adapters, webhooks, refunds, reconciliation
│   ├── merchant/             # Merchant ops, settlements, statement reconciliation
│   ├── riskcompliance/       # Risk rules, advisory AI guard, AML cases, SAR reporting
│   ├── money/                # Overflow-safe integer minor-unit arithmetic
│   └── platform/             # Config, DB pool, Redis, rate limit, middleware, server
├── migrations/               # Versioned PostgreSQL migrations (000001–000008)
├── .github/workflows/        # CI quality/security gates & atomic CD/rollback
├── Dockerfile                # Multi-stage distroless non-root image (api, migrate, outbox-relay)
└── docker-compose.yml        # Local PostgreSQL 16 + Redis 7 + API stack (+ `eventing` profile)
```

---

## Documentation Index

### Architecture & Domain Guides
- [Architecture Overview](docs/ARCHITECTURE.md) & [ADRs](docs/ADR/README.md)
- [Database Design](docs/DATABASE.md) & [Entity-Relationship Diagram](docs/ERD.md)
- [API Specification](docs/API_SPECIFICATION.md) & [OpenAPI 3.1](docs/openapi.yaml)
- [Financial Core](docs/FINANCIAL_CORE.md) | [Transaction Engine](docs/TRANSACTION_ENGINE.md) | [Payments Integration](docs/PAYMENTS_INTEGRATION.md)
- [Merchant Operations](docs/MERCHANT_OPERATIONS.md) | [Risk & Compliance](docs/RISK_AND_COMPLIANCE.md)
- [Web Ecosystem](docs/WEB_ECOSYSTEM.md) | [Security Architecture](docs/SECURITY.md) | [RBAC Design](docs/RBAC.md)
- [Hasura GraphQL Layer](docs/HASURA.md) (permissions, Actions, Event Trigger, deployment, V2->V3 metadata migration)

### Operations, Readiness & Independent Audit Reports
- [Observability](docs/OBSERVABILITY.md) (metrics, OpenTelemetry tracing, gRPC health, pprof, Prometheus alerts, Grafana, Tempo/Loki stack, k6, limits)
- [Disaster Recovery & Rollback Runbook](docs/DISASTER_RECOVERY.md)
- [Production Readiness Report](docs/PRODUCTION_READINESS_REPORT.md) | [Phase 12 Delivery & Verification Log](docs/PHASE12_DELIVERY.md)
- **Independent Engineering Audit (`docs/audit/`):**
  - [Architecture Audit](docs/audit/ARCHITECTURE_AUDIT.md)
  - [Security Audit](docs/audit/SECURITY_AUDIT.md)
  - [Financial & Ledger Audit](docs/audit/FINANCIAL_AUDIT.md)
  - [Database Integrity Audit](docs/audit/DATABASE_AUDIT.md)
  - [Performance Audit](docs/audit/PERFORMANCE_AUDIT.md)
  - [Production Readiness & Remediation Roadmap](docs/audit/PRODUCTION_READINESS.md)
- [Task Tracker](TASKS.md) & [Development Roadmap](docs/DEVELOPMENT_ROADMAP.md)
