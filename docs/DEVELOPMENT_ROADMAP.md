# Development Roadmap

This roadmap follows the master execution order: complete a phase with verified tests before starting the next. Dates are intentionally omitted until team capacity and regulatory dependencies are known. Real-money capabilities remain disabled until approvals exist.

## Phase overview

| Phase | Focus | Status | Entry condition / exit gate |
|---|---|---|---|
| 1 | Backend Foundation | **Complete** | Delivered in this repository; verified by unit, integration, race, and Compose checks |
| 2 | Identity, Customer, KYC, RBAC | Next | Exit gate: protected flows with MFA/session/RBAC/audit tests, no default credentials |
| 3 | Financial Core | Planned | Entry: Phase 2 auth/RBAC/audit verified. Exit: ledger invariants, idempotency, concurrency, outbox, reversal, reconciliation hooks proven on PostgreSQL |
| 4 | Payments and Merchants | Planned | Entry: Financial Core verified. Exit: sandbox providers/QR/VA/bills/merchant collection with state machines and UNKNOWN handling |
| 5 | Operations and Risk/Compliance | Planned | Entry: ledger and payments. Exit: settlement, reconciliation, fraud/risk, compliance, reporting |
| 6 | Applications | Planned | Entry: stable API contracts. Exit: Flutter, Next.js customer/admin/merchant apps with E2E coverage |
| 7 | Production Readiness | Planned | Entry: business phases complete. Exit: K8s/Helm, observability, backups/DR, security/performance sign-off, regulatory approval gate |
| 8 | Controlled Pilots and Launch | Not authorized | Requires explicit legal, regulatory, operational, partner, and business approval |

## Phase 1: Backend Foundation (complete)

Delivered: Go module, Clean Architecture-compatible foundation, Gin server, env config, pgx pool, Redis client, embedded migrations, Zerolog, manual DI, middleware chain, envelopes/errors, JSON validation, health probes, graceful shutdown, Dockerfile, Compose, Makefile, GitHub Actions, unit/integration tests, documentation.

Exit verification is recorded in [TASKS.md](../TASKS.md) and the final engineering report. Phase 2 may begin.

## Phase 2: Identity, Customer, and KYC

### Milestone 2.1 Identity and access

- Choose and document identity approach: maintained OIDC/OAuth provider versus a carefully scoped local implementation (ADR required).
- User lifecycle, secure password hashing with Argon2id if local credentials are used, login throttling, lockout, password reset.
- Short-lived access tokens, refresh rotation and reuse detection, revocation, session and device management.
- MFA (TOTP/WebAuthn as supported), recovery procedure.
- RBAC tables and seed migrations, permission policy package, deny-by-default, maker-checker foundation.
- Audit event writer and protected admin/user endpoints.

### Milestone 2.2 Customer and KYC

- Customer profile/address with PII classification, masking, and field-level encryption plan.
- KYC submission, document upload via private object storage abstraction, malware-scanning status, review queue, status history.
- Consent versioning and audit trail.
- KYC provider interface plus local sandbox adapter; no real provider claims without credentials.
- Customer web API under `/api/v1`; mobile-ready contracts.

### Phase 2 exit gate

- Registration/login/MFA/refresh/logout/session tests pass.
- RBAC/IDOR/cross-tenant/privilege-escalation tests pass.
- KYC state transitions and audit logs verified in PostgreSQL.
- No default admin password; test fixtures synthetic.
- OpenAPI and contract tests updated.
- Rate limiting extended to authenticated user/merchant dimensions while retaining IP abuse protection.

## Phase 3: Financial Core

### Milestone 3.1 Ledger engine

- Accounts, wallets, chart of accounts, ledger accounts, journal transactions, entries, balance projections.
- Integer minor-unit money type per currency; IDR integer rupiah.
- Database constraints and tests for debit=credit per currency, minimum two entries, immutability, reversal-only corrections.
- Atomic posting workflow with row-level locking / conditional updates, idempotency, limits, authorization, audit, transactional outbox.

### Milestone 3.2 Transfers and transactions

- Internal transfer vertical slice; external transfer provider boundary and sandbox adapter.
- Balance projections, statements, transaction history, cursor pagination.
- Transactional outbox relay, idempotent consumers, dead-letter handling, Kafka wiring when justified.
- Concurrency and crash/failure injection tests verifying database state.

### Phase 3 exit gate

All financial invariants and concurrency tests in [TESTING_STRATEGY.md](TESTING_STRATEGY.md) pass; reconciliation hooks exist; no real-money route enabled.

## Phase 4: Payments and Merchants

- Payment abstraction, provider interface, sandbox adapters.
- QR create/scan sandbox, virtual accounts, bill payments.
- Merchant onboarding, tenant isolation, merchant users, dashboard data, payment collection.
- External payment state machine with `PENDING`/`UNKNOWN`, saga/compensation, timeouts, retries, provider callback signature verification and replay prevention, provider reconciliation.

Exit gate: sandbox end-to-end payments, duplicate callback tests, timeout/unknown reconciliation tests, tenant isolation tests.

## Phase 5: Operations, Risk, Compliance

- Settlement batches/items and maker-checker execution.
- Reconciliation runs/items, break resolution, reports.
- Risk rules, events, cases; fraud scoring/anomaly detection as advisory, explainable reasons, human review for high-risk decisions.
- AML screening cases, suspicious activity reporting workflow.
- Audit log query/export, notification logs, reporting, enterprise administration.

Exit gate: maker-checker tests, reconciliation against simulated provider files, risk evidence persistence, compliance audit review.

## Phase 6: Applications

- Flutter mobile: all specified screens with Riverpod, GoRouter, Dio, secure storage, biometrics where supported.
- Next.js customer web, admin dashboard, merchant portal with TypeScript, Tailwind, TanStack Query, Zod.
- Design system implementing the navy/gold accessible enterprise fintech language.
- Every visible control works; loading/empty/error/retry states; confirmation before financial actions; success only after backend confirmation.

## Phase 7: Production Readiness

- Kubernetes manifests and Helm charts with probes, resources, network policies, PodDisruptionBudget, non-root security context.
- Vault/managed secrets, KMS field encryption, object storage.
- OpenTelemetry, Prometheus/Grafana/Loki, alerting.
- Backup automation, restore drills, DR documentation, load/stress/spike/soak tests, SAST/DAST/container scanning, independent penetration test.
- Regulatory/compliance sign-off and partner approvals.

## Phase 8: Controlled Launch (requires approval)

Only after Phase 7 and explicit written approvals may real-money services be enabled. Launch by limited pilot, monitored rollback criteria, daily reconciliation, incident response, and compliance oversight.
