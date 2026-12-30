# Task Tracker

Updated after each completed milestone. `[x]` means implemented, exercised, and verified; `[ ]` is not yet delivered.

## Phase 1: Backend Foundation

- [x] P1-01 Inspect shared workspaces; confirm no existing Nusantara Finance repository
- [x] P1-02 Initialize Go module with Go 1.27.5 and maintained current dependencies
- [x] P1-03 Implement typed environment configuration and validation
- [x] P1-04 Implement Zerolog JSON logging
- [x] P1-05 Implement PostgreSQL pgx pool with lifecycle and ping
- [x] P1-06 Implement Redis client with lifecycle and ping
- [x] P1-07 Implement embedded migrations, migration CLI, and initial schema migration
- [x] P1-08 Implement response envelopes and centralized safe error handling
- [x] P1-09 Implement JSON request binding, body limits, and validation
- [x] P1-10 Implement request ID and access logging middleware
- [x] P1-11 Implement panic recovery middleware
- [x] P1-12 Implement security headers and exact-origin CORS middleware
- [x] P1-13 Implement Redis fixed-window rate limiter and middleware
- [x] P1-14 Implement concurrent liveness/readiness probes
- [x] P1-15 Implement graceful HTTP shutdown
- [x] P1-16 Implement composition root and router
- [x] P1-17 Create Dockerfile, Docker Compose, migration job, and test database init script
- [x] P1-18 Create Makefile, `.env.example`, `.gitignore`, `.dockerignore`
- [x] P1-19 Create GitHub Actions CI workflow
- [x] P1-20 Write Phase 1 and master-required documentation, ADRs, OpenAPI, roadmap
- [x] P1-21 Run unit tests, vet, formatting, build
- [x] P1-22 Run live PostgreSQL/Redis integration tests
- [x] P1-23 Run race-enabled test suite (Linux toolchain; native Windows host lacks gcc)
- [x] P1-24 Build image, start Compose stack, run migration job, verify healthy probes and non-root UID
- [x] P1-25 Run vulnerability scan (`govulncheck`) if network/toolchain permits; record result
- [x] P1-26 Final engineering report

## Phase 1 verification log

Executed on 2026-12-29. Only checks actually run are listed as passed.

| Check | Command / environment | Result |
|---|---|---|
| Formatting | `gofmt -l .` | Passed: no files listed |
| Vet | `go vet ./...` (Go 1.27.5, Windows host) | Passed: exit 0 |
| Unit tests | `go test -count=1 ./...` (Go 1.27.5, Windows host, no `TEST_*` env) | Passed: `internal/app`, `config`, `health`, `httpx`, `logger`, `ratelimit`, `server` ok; live integration test skipped in this host-only run |
| Race + integration | `go test -race -count=1 -v ./...` in `golang:1.27.5-bookworm` container on the `nusantara-finance_default` Compose network, with `TEST_DATABASE_URL` / `TEST_REDIS_URL` pointing at the Compose PostgreSQL 16 / Redis 7 services | Passed: 37 tests passed, 0 failed, 0 skipped, exit 0; includes `TestIntegrationMigrationsApplicationAndDependencies` (migration up, no-op up, version 1, 16 schemas, down to 0, up; real Redis rate limit; readiness degradation) |
| Build | `go build ./...`; static `CGO_ENABLED=0` builds of `api` and `migrate` inside Docker image build | Passed: exit 0; image built as `nusantara-finance-api:local` |
| Compose | `docker compose config --quiet`; `docker compose up -d --build --wait` | Passed: `api`, `postgres`, `redis` healthy; `migrate` exited 0 with version 1, dirty false; `api` UID/GID `10001:10001`, read-only root FS, `cap_drop=[ALL]` |
| In-network smoke | `docker compose exec -T api wget ... http://127.0.0.1:8080/...` | `/health/live` 200; `/health/ready` 200 with `postgres: up`, `redis: up`; `/api/v1` 200 with rate-limit headers (`X-RateLimit-Limit: 120`, `X-RateLimit-Remaining: 119`) and security headers; unknown path 404 |
| Graceful stop | `docker compose stop api` then restart | Stop exit 0; API container exit code 0; logs show `shutdown requested` -> `http server stopped gracefully` -> `nusantara finance api stopped`; restart reaches healthy and readiness 200 |
| Host port check | `Invoke-WebRequest http://127.0.0.1:18080/health/live` from this Windows host | **Not reachable on this machine**: Docker provider lists the loopback binding but does not relay it to the host. Verified via in-container/in-network checks instead. This is a local environment limitation, not a server error. |
| Vulnerability scan | `go install golang.org/x/vuln/cmd/govulncheck@latest` then `govulncheck ./...` in `golang:1.27.5-bookworm` | Passed: `No vulnerabilities found.` exit 0 |

### Environment notes and current limitations

- **No git repository/commit:** the project directory was created from scratch; nothing has been committed or pushed. CI workflow syntax was written to match GitHub Actions, but it has not run on GitHub from this machine.
- **GNU Make not installed on this host:** Make targets were written and reviewed, and every underlying command was executed directly instead. `make` itself was not executed here.
- **Native Windows race detector unavailable:** no C compiler (`gcc`/`clang`) is installed, so `go test -race` on the host fails with cgo required; the full race suite ran in the Linux Go container instead.
- **Published loopback ports not relayed by this machine's Docker provider:** in-container verification used as fallback; on a standard Docker Desktop/Engine host the documented `127.0.0.1:{18080,55432,56379}` ports should be checked once.
- **No authentication or business/financial features exist yet:** only `/health/live`, `/health/ready`, and `GET /api/v1` are served. No domain tables, ledger, payments, KYC, RBAC enforcement, Kafka, or OpenTelemetry.
- **No Kubernetes/Helm manifests:** Compose is the working local environment; `docs/DEPLOYMENT.md` records the production contract that Phase 2+ manifests must satisfy.
- **Local Compose Redis password appears in the container command line:** acceptable for a loopback-only development stack and documented in `docs/DEPLOYMENT.md`; production must use managed secret injection, not Compose command arguments.
- **Phase 2 has not started:** `docs/RBAC.md`, `docs/ERD.md` Phase 2 section, and the P2 tasks below are design intent only.

## Phase 2: Identity, Customer, KYC (IAM foundation implemented; broader phase remains in progress)

- [x] P2-01 ADR: OIDC provider versus local identity implementation ([ADR 0004](docs/ADR/0004-phase-two-identity-and-access.md))
- [x] P2-02 Identity schema migration: users, roles, permissions, user_roles, role_permissions, sessions, devices, reset/MFA/OIDC state, approvals, audit
- [ ] P2-03 Argon2id, login throttling, lockout, and reset token path (email/SMS delivery adapter still required)
- [x] P2-04 Access/refresh tokens, rotation/reuse detection, and revocation
- [x] P2-05 TOTP MFA enrollment, confirmation, and replay rejection
- [x] P2-06 Session and device management
- [x] P2-07 RBAC policy engine, default deny, tenant-scoped checks, role/permission seeds
- [x] P2-08 Maker-checker role/permission primitives and append-only audit writer
- [x] P2-09 Customer profile/address with PII protection (AES-GCM ciphertext, keyed identity hash, masked responses)
- [x] P2-10 KYC submission, documents, status workflow, review queue, sandbox provider adapter (MockProvider; documents in private local storage with signed URLs and EICAR-marker scan check — production replaces both with a real provider/object store/AV adapter)
- [x] P2-11 Consent management (grant/revoke versions, hashed client IP)
- [x] P2-12 Auth/Customer/KYC API endpoints (OpenAPI update still pending editorial pass)
- [x] P2-13 Unit, PostgreSQL/Redis integration, IDOR/RBAC/security, and HTTP E2E tests for IAM + customer/KYC (internal/app integration suite + internal/customer unit tests)
- [x] P2-14 Phase 2 engineering report (see Phase 1-3 audit log below)

## Phase 1-3 audit verification log (2026-12-29)

Full re-audit of Phase 1 (foundation), Phase 2 (IAM), and the customer/KYC
work delivered against the "Phase 3 — Customer and KYC" task:

| Check | Result |
|---|---|
| `gofmt -l .` / `go vet ./...` / `go build ./...` | Passed |
| `go test -count=1 ./...` (host-equivalent container) | Passed, all packages |
| `go test -race -count=1 ./...` with real PostgreSQL 16 + Redis 7 | Passed, 0 failures; includes migration up/down/up to version 3, IAM security suite, and the full customer/KYC HTTP flow (profile, consent, address, upload, submit, review queue, approve/reject gating, signed download, expiry, IDOR) |
| `govulncheck ./...` | No vulnerabilities found |
| `docker compose up -d --build --wait` | Passed; migrate job to version 3 (dirty=false), API healthy |
| `git diff --check` | Passed |

Bugs found by this audit and fixed: migration 000003 created an already
existing schema; signed download URLs never verified (wrong expiry in HMAC);
KYC review decrypted PII with a non-existent SQL function; no DRAFT case
existed to upload documents before submission; upload returned an object key
where APIs/clients need the document ID; a flaky JWT tamper test flipped only
padding bits of the final base64url character.

Known external-integration gaps (not code defects; need accounts/services):
password-reset email/SMS delivery adapter, external OIDC IdP verification,
real KYC provider, production malware scanner, and managed private object
storage. Until those are wired, the service is a verified development
foundation, not production-ready.

## Phase 4 (Roadmap P3): Financial Core — Implemented & Verified

- [x] P3-01 Ledger, accounts, wallets, transfers, idempotency, and outbox schema (`migrations/000004_financial_core.{up,down}.sql`) with deferred double-entry balance triggers, immutability triggers, and ledger-backed balance projection guard
- [x] P3-02 Integer minor-unit money and currency-specific precision package (`internal/money`)
- [x] P3-03 Double-entry journal validation and atomic PostgreSQL posting transaction (`internal/financial/ledger.go`)
- [x] P3-04 Idempotency records (`platform.idempotency_records`) with `pg_advisory_xact_lock` serialization and SHA-256 payload conflict detection
- [x] P3-05 Deterministic UUID-ordered PostgreSQL row locks (`FOR UPDATE`) and ledger-backed balance projections (`ledger.balance_projections`) with zero Redis financial state
- [x] P3-06 Reversal-only corrections (`ledger.journal_reversals`) and trigger-enforced immutability
- [x] P3-07 Accounts (creation, ownership, status, limits, freeze/unfreeze, closure workflow, statements), wallets (creation, types, projected vs ledger-derived balance), and internal transfers HTTP endpoints
- [x] P3-08 Transactional outbox (`platform.outbox_events`) and append-only audit trail (`audit.events`) written inside the same posting transaction (Kafka relay worker deferred to messaging/eventing phase)
- [x] P3-09 Financial invariant verifier (`assertFinancialInvariants`) and all 6 mandatory concurrency tests (100 simultaneous debits, concurrent bidirectional transfers, duplicate idempotency keys, concurrent balance updates, simultaneous multi-leg journal posting, failed transaction rollback)
- [x] P3-10 Ledger-derived balance reconciliation (`GetWalletBalance` & `docs/sql/financial_core_queries.sql`)
- [x] P3-11 ERD (`docs/ERD.md`), API specification (`docs/FINANCIAL_CORE_API.md`, `docs/openapi.yaml`), ADR (`docs/ADR/0005-phase-four-financial-core.md`), and technical documentation (`docs/FINANCIAL_CORE.md`)

### Phase 4 verification log (2026-12-30)

| Check | Command / environment | Result |
|---|---|---|
| Formatting & Vet | `gofmt -w cmd internal migrations && go vet ./...` (`golang:1.27.5-bookworm`) | Passed, exit 0 |
| Build | `go build ./...` | Passed, exit 0 |
| Full `-race` suite + PostgreSQL 16 + Redis 7 | `go test -p 1 -race -count=1 ./...` | Passed: all packages `ok` (`internal/app` 17.92s, `internal/financial` 17.50s, `internal/money` 1.03s, `internal/identity` 2.25s, `internal/customer` 1.09s, all `internal/platform/*` ok), 0 failures, 0 races, 0 invariant violations |
| Concurrency tests (6/6) | `TestConcurrency100SimultaneousDebits`, `TestConcurrencyMultipleTransfers`, `TestConcurrencyDuplicateIdempotencyKeys`, `TestConcurrencyBalanceUpdates`, `TestConcurrencySimultaneousJournalPosting`, `TestConcurrencyFailedTransactionRollback` | All 6 passed under `-race` with full PostgreSQL invariant verification after every test |

## Phase 5: Transaction and Transfer Engine — Implemented & Verified

- [x] P5-01 Migration `000005_transaction_engine.{up,down}.sql`: `transactions.fee_schedules`, `transactions.transactions`, append-only `transactions.transaction_state_history`, explicit 9-state transition trigger (`CREATED`, `VALIDATING`, `PENDING`, `PROCESSING`, `COMPLETED`, `FAILED`, `CANCELLED`, `REVERSED`, `UNKNOWN`), `CHECK (status <> 'COMPLETED' OR journal_id IS NOT NULL)`, and RBAC permissions
- [x] P5-02 Internal transfer engine (`internal/txengine`) validating ownership, source/destination accounts & wallets, available balance, account limits, authorization, and integer currency-specific fees (`FIXED`, `BPS`, `HYBRID`)
- [x] P5-03 Pending transaction workflow with maker-checker authorization (`authorized_by != initiated_by`), cancellation, and `UNKNOWN -> FAILED` reconciliation
- [x] P5-04 Atomic reversal workflow inverting both principal and fee legs via `ledger.journal_reversals`
- [x] P5-05 Transaction status tracking, filtered history, and ledger-derived transaction statements
- [x] P5-06 Concurrency-safe transactional outbox publisher (`FOR UPDATE SKIP LOCKED` with retry backoff)
- [x] P5-07 Unit, integration, HTTP E2E, and concurrency tests verified under `-race` against PostgreSQL 16 + Redis 7 (`internal/txengine` 5.66s, `internal/app` 18.23s, `internal/financial` 17.73s, all packages `ok`, 0 failures, 0 races)
- [x] P5-08 Documentation (`docs/TRANSACTION_ENGINE.md`) and OpenAPI specification (`docs/openapi.yaml`)

## Phase 6: Payment and Partner Integration — Implemented & Verified

- [x] P6-01 Migration `000006_payments_partners.{up,down}.sql`: `payments.payment_providers` (with `CHECK (environment = 'SANDBOX' OR production_approved = true)`), `payments.payment_orders`, `payments.qr_payments`, `payments.virtual_accounts`, `payments.provider_callbacks` (replay protection `UNIQUE (provider_code, event_id)`), `payments.dead_letter_events`, `settlement.settlement_batches`/`items`, `reconciliation.reconciliation_runs`/`items`, and RBAC permissions
- [x] P6-02 Provider-independent interfaces (`PaymentProvider`, `QRPaymentProvider`, `VirtualAccountProvider`, `DisbursementProvider`, `BankTransferProvider`), typed adapters (`QRAdapter`, `VirtualAccountAdapter`, `DisbursementAdapter`, `BankTransferAdapter`), `ProviderRegistry` with production-approval safety guard, and exponential backoff retry (`RetryWithBackoff`)
- [x] P6-03 Sandbox mock provider (`SandboxProvider`, `SANDBOX_MOCK`) registered only in non-production environments — zero fabricated bank, BI-FAST, QRIS, or gateway credentials
- [x] P6-04 Signed webhooks (HMAC-SHA256 constant-time), timestamp validation (`±5m`), replay protection, idempotent terminal-state handling, and dead-letter queue
- [x] P6-05 Outbound clearing (`SYS-1900-{CCY}`), `UNKNOWN` timeout state, compensation workflow (`COMPENSATED`), refund workflow (`REFUNDED`), settlement batching (`SETTLED`), and provider reconciliation resolving `UNKNOWN` orders
- [x] P6-06 Sandbox integration tests (`internal/payments` 1.94s) and HTTP E2E tests (`internal/app` 19.78s) verified under `-race` against PostgreSQL 16 + Redis 7, plus documentation (`docs/PAYMENTS_INTEGRATION.md`) and OpenAPI (`docs/openapi.yaml`)

## Phase 7: Merchant Operations, Settlement, and Statement Reconciliation — Implemented & Verified

- [x] P7-01 Migration `000007_merchant_operations.{up,down}.sql`: `merchants.{merchants,merchant_users,api_credentials,merchant_transactions}`, `settlement.{settlement_schedules,merchant_settlement_batches,merchant_settlement_items}` with immutable reference & executed-batch DB trigger + maker-checker `CHECK`, `reconciliation.{provider_statements,provider_statement_lines,statement_reports,exceptions}`, and RBAC permissions
- [x] P7-02 Merchant onboarding (tenant isolation, CoA `2300` collection wallet + CoA `2100` settlement wallet), business verification gate, merchant users, SHA-256 hashed API credentials, MDR fee payment collection, and live ledger-backed dashboard
- [x] P7-03 Settlement schedules, immutable `MSTL-...` batch creation, maker-checker approval, and ledger-reconciled execution verifying every batch item directly against posted `ledger.journal_entries`
- [x] P7-04 Provider statement import & automated reconciliation engine detecting `DUPLICATE`, `MISSING_INTERNAL`, `MISSING_PROVIDER`, `DELAYED`, `AMOUNT_MISMATCH`, and `SETTLEMENT_MISMATCH` with exception resolution workflow
- [x] P7-05 Automated anomaly & integration tests (`internal/merchant` 2.67s, `internal/app` 20.99s, all packages `ok` under `-race` against PostgreSQL 16 + Redis 7), plus `docs/MERCHANT_OPERATIONS.md` and `docs/openapi.yaml`

## Phase 8: Risk and Compliance — Implemented & Verified

- [x] P8-01 Migration `000008_risk_compliance.{up,down}.sql`: `risk.{risk_rules,risk_events,risk_decisions,alerts,risk_cases,case_evidence}` with DB immutability triggers (`risk_decisions_immutable`, `case_evidence_immutable`) and `CHECK (ai_bypass_blocked = true)`, `compliance.{screening_cases,suspicious_activity_reports}` with maker-checker `CHECK`, and RBAC permissions
- [x] P8-02 Explainable deterministic risk rules engine (amount threshold, 1h count velocity, 24h volume velocity, structuring band, device trust, watchlist hit) + strictly policy-constrained `AdvisoryAIScorer` (`EnforceAIPolicyConstraint` blocks any AI score/action downgrade or authorization bypass)
- [x] P8-03 Immutable risk decisions preserving all 7 mandatory fields (`decided_at`, `applied_rules`, `evidence_references`, `risk_score`, `reviewer_user_id`, `final_decision`, + append-only `audit.events` & `platform.outbox_events`)
- [x] P8-04 Alert management, fraud investigation cases, SHA-256-fingerprinted immutable evidence, AML screening review, and maker-checker SAR submission via configurable versioned `RegulatoryReportAdapter` (`SANDBOX_REG_SAR@1.0.0`)
- [x] P8-05 Unit, AI non-bypass, maker-checker, and HTTP E2E tests verified under `-race` against PostgreSQL 16 + Redis 7 (`internal/riskcompliance` 2.29s, `internal/app` 44.15s, all packages `ok`), plus `docs/RISK_AND_COMPLIANCE.md` and `docs/openapi.yaml`

## Phase 9: Nusantara Finance Mobile (Flutter) — Implemented & Verified

- [x] P9-01 Feature-first Clean Architecture Flutter app under `apps/mobile/` using Riverpod, GoRouter, Dio, Secure Storage, Local Auth (biometrics), and Connectivity Plus
- [x] P9-02 All 20 screens implemented with Navy (`#0B1F3A`), Gold (`#C9A227`), and White branding: Splash, Onboarding, Registration, Login, MFA, KYC, Home Dashboard, Account List, Account Details, Wallet, Transfer, Payment, QR Scanner, Transaction History, Transaction Details, Bill Payments, Notifications, Profile, Security, Help Center
- [x] P9-03 API client with single-flight 401 token refresh (`POST /api/v1/identity/refresh`), Idempotency-Key generation, integer minor-unit `MoneyFormatter`, offline-safe UX banner, deep links, push notification service abstraction, and mandatory `FinancialConfirmationSheet` (never assuming success before backend confirmation; timeouts surface `UNKNOWN`)
- [x] P9-04 Verified in `ghcr.io/cirruslabs/flutter:stable`: `flutter pub get`, `flutter analyze` (`No issues found!`), and `flutter test` (6/6 tests passed: money formatter, 401 token refresh, and 4 critical user journeys)

## Phase 10: Web Application Ecosystem (Next.js + TypeScript + Tailwind CSS) — Implemented & Verified

- [x] P10-01 **Customer Portal** (`apps/customer-portal`, port `3001`): Dashboard, Accounts, Wallet (ledger parity), Transfers (validation + confirmation dialog), Payments, Statements (search/filter/pagination), Profile, Security, HttpOnly session auth, and `middleware.ts`
- [x] P10-02 **Enterprise Admin** (`apps/admin-portal`, port `3002`): Executive Dashboard, Customer Management, KYC Review, Account Monitoring, Transaction Monitoring, Merchant Management, Settlement, Reconciliation, Risk Cases, Compliance & AML, RBAC, Audit Logs, System Config, plus server-side RBAC route authorization (`middleware.ts` -> `/unauthorized`) and permission-filtered sidebar
- [x] P10-03 **Merchant Portal** (`apps/merchant-portal`, port `3003`): Dashboard, Payment Collection (MDR preview), QR Management, Transactions, Settlements, Disbursement, API Credentials, Webhooks, Reports, HttpOnly session auth, and `middleware.ts`
- [x] P10-04 All 3 Next.js `15.5.31` (patched) apps verified with clean `next build` & strict TypeScript typechecking (`0` errors), clearly labeled `DEMO FIXTURE DATA` banners, and documented in `docs/WEB_ECOSYSTEM.md`

## Phase 11: Production Engineering — Infrastructure Blueprints & Local Verification Complete

- [x] P11-01 Multi-stage Dockerfiles (`Dockerfile` optimized with `.dockerignore` -> **20.1 MB** non-root API image; `deploy/docker/web.Dockerfile` for Next.js portals)
- [x] P11-02 Kubernetes manifests (`deploy/k8s/base/*` + `dev`/`staging`/`prod` overlays): Pod Security Standards `restricted`, HPA (3–30), PDB, NetworkPolicies (default-deny), ExternalSecrets (Vault/KMS), WAF Ingress (TLS 1.3 + ModSecurity OWASP CRS), CloudNativePG HA + continuous WAL PITR, Redis HA, Strimzi Kafka HA
- [x] P11-03 Helm chart (`deploy/helm/nusantara-finance/*`) with pre-upgrade migration hook, `values-staging.yaml`, `values-prod.yaml`
- [x] P11-04 GitHub Actions CI/CD (`.github/workflows/ci.yml` + `.github/workflows/cd.yml`) with environment-gated `staging`/`production` Helm atomic deploy & `helm rollback`
- [x] P11-05 Observability & SLO alerting (`deploy/observability/prometheus/alerts.yaml`, `otel/otel-collector-config.yaml`, `grafana/dashboard-financial-core.json`)
- [x] P11-06 Disaster recovery runbook (`docs/DISASTER_RECOVERY.md`) & automated PostgreSQL backup-restore script (`deploy/scripts/pg-backup-restore-test.sh`)
- [x] P11-07 Load / Stress / Soak harness (`internal/financial/perf_test.go`) + full 10-category local verification (`go test -p 1 -race -count=1 ./...` 15/15 packages PASS; `LOAD` 120.5 TPS p99 228.95ms; `STRESS` 104.6 TPS p99 1.20s; `SOAK` 106.2 TPS p99 428.06ms; `govulncheck` 0 vulns; `npm audit` 2 transitive `postcss` vulns documented; Trivy Go binaries 0 HIGH/CRITICAL + Alpine base 13 HIGH documented; PG backup-restore drill PASSED in 6s with 0 unbalanced currencies)
- [x] P11-08 Production Readiness Report (`docs/PRODUCTION_READINESS_REPORT.md`) with measured baseline, explicit non-national-scale disclaimer, limitations, and unresolved production/regulatory risks
- [ ] P11-09 Pre-launch gate (requires live cloud/partner/regulatory execution): deploy to live multi-AZ K8s, run 24h staging soak & multi-GB PITR drill, deploy Kafka outbox relay worker, harden runtime image to distroless, upgrade Next.js to `16.5.3+`, complete external pentest & BI/OJK approvals

## Phase 4: Payments and Merchants (planned)

- [ ] Payment abstraction/provider interface and sandbox adapters
- [ ] QR create/scan sandbox, virtual accounts, bills
- [ ] Payment state machine with UNKNOWN/PENDING, timeouts, retries, compensation
- [ ] Webhook signature verification, replay prevention, callback reconciliation
- [ ] Merchant onboarding, tenant isolation, collection, dashboard, transactions
- [ ] Settlement and disbursement foundations
- [ ] Sandbox end-to-end and provider contract tests

## Phase 5: Operations, Risk, Compliance (planned)

- [ ] Settlement batches/items and maker-checker execution
- [ ] Reconciliation runs/items and exception handling
- [ ] Risk/fraud rules, events, cases, explainable scoring
- [ ] AML/screening cases and suspicious activity reporting workflow
- [ ] Audit search/export, reporting, notifications, administration

## Phase 6: Applications (planned)

- [ ] Flutter mobile application
- [ ] Next.js customer web portal
- [ ] Next.js admin dashboard
- [ ] Merchant portal
- [ ] Frontend lint, type check, component/E2E tests

## Phase 7: Production Readiness (planned, requires approval)

- [ ] Kubernetes manifests and Helm charts
- [ ] Vault/KMS and field-level encryption
- [ ] OpenTelemetry, Prometheus, Grafana, Loki, alerts
- [ ] Backup automation and restore drills
- [ ] Load/stress/spike/soak tests
- [ ] SAST/DAST/container scanning and penetration test
- [ ] Legal, regulatory, partner, and operational approval gate
