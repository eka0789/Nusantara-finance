# Nusantara Finance — Independent Production Readiness Assessment & Remediation Roadmap

**Audit Date:** 2026-12-30  
**Scope:** Categories 18 (CI/CD Reliability), 20 (Disaster Recovery), and holistic Go/No-Go Production Readiness Verdict across all 20 audit categories.

---

## Overall Verdict: **NO-GO FOR LIVE PRODUCTION (STRONG ENGINEERING FOUNDATION — P0 BLOCKERS REMAIN)**

> **Regulatory & Certification Disclaimer:**  
> Nusantara Finance is **NOT** certified or approved for live real-money operations, national-scale deployment, PCI-DSS, ISO 27001, or Bank Indonesia (PJP / BI-FAST / QRIS) / OJK / PPATK regulatory compliance. No claim of regulatory compliance or certification may be made without independent third-party penetration testing, external compliance audits, approved partner contracts, and formal regulatory licensing.

---

## CI/CD & Disaster Recovery Audit Findings (Categories 18 & 20)

| ID | Severity | Category | Summary | Status |
| :--- | :--- | :--- | :--- | :--- |
| OPS-01 | **CRITICAL** | 18. CI/CD | `cd.yml` referenced non-existent `values-production.yaml` (file is `values-prod.yaml`) and mismatched namespace `nusantara-finance-production` vs `nusantara-finance-prod` | **FIXED** (`.github/workflows/cd.yml` standardized to `staging`/`prod`) |
| OPS-02 | **CRITICAL** | 18. CI/CD | `cd.yml` exited `0` (false success) when `KUBECONFIG_B64` was missing, defaulted `image_tag` to mutable `latest`, lacked `concurrency:` lock & `timeout-minutes` | **FIXED** (`.github/workflows/cd.yml` fails closed, rejects `latest`, adds `concurrency` + `timeout-minutes: 20` + `persist-credentials: false` + secure temp kubeconfig cleanup) |
| OPS-03 | **HIGH** | 18. CI/CD | No CI job publishes signed container images (cosign/SBOM); all GitHub Actions & `govulncheck` are tag-pinned instead of SHA-pinned; `web.Dockerfile` never scanned in CI | **OPEN (P0/P1)** |
| OPS-04 | **HIGH** | 17/18. Helm | `templates/migration-job.yaml` lacked `automountServiceAccountToken: false`, `seccompProfile: RuntimeDefault`, `resources`, `activeDeadlineSeconds`, `/tmp` mount, and pod labels | **FIXED** (`deploy/helm/nusantara-finance/templates/migration-job.yaml`) |
| OPS-05 | **HIGH** | 20. DR | `pg-backup-restore-test.sh` reported `PASSED` even if invariants failed and omitted 4 of 5 invariants | **FIXED** (`deploy/scripts/pg-backup-restore-test.sh` now asserts all 5 invariants and fails closed) |
| OPS-06 | **HIGH** | 20. DR | CloudNativePG missing `s3Credentials`, multi-AZ anti-affinity, S3 Object Lock (WORM), KMS CMK encryption, cross-region replication, and warm-standby DR cluster | **OPEN (P0)** |
| OPS-07 | **MEDIUM** | 18 / 20 | CI missing `helm lint`/`kustomize build`/`kubeconform`/`trivy config`; DR runbook omits Vault/KMS key escrow recovery, KYC object storage DR, and post-PITR outbox replay procedures | **OPEN (P1)** |

---

## Summary of Fixes Implemented During This Audit

1. **Payment Auto-Compensation Safety (`internal/payments/orders.go`):** Ambiguous network/transient errors now route to `UNKNOWN` instead of auto-compensating (preventing double-spend).
2. **Delayed Inbound Reconciliation — Scenario G (`internal/payments/settlement_recon.go`):** `ReconcileProvider` now reconciles `PENDING` inbound orders and posts the `FUNDING` ledger journal atomically.
3. **Cross-User Idempotency IDOR (`internal/financial/transfers.go`, `internal/txengine/engine.go`):** Scoped idempotency keys per `p.UserID`.
4. **Cross-Tenant IDOR & Merchant Privilege Escalation (`internal/identity/service.go`, `internal/financial/ledger.go`, `internal/payments/settlement_recon.go`, `internal/merchant/service.go`):** Enforced target `tenant_id` checks, `OWNER` role for merchant management, and `la.status = 'ACTIVE'` for merchant ledger posting.
5. **Global API Rate Limiting (`internal/app/router.go`) & Production KYC Guard (`internal/app/app.go`):** Mounted `middleware.RateLimit` on `/api/v1`; gated `customer.MockProvider{}` to non-production.
6. **Overflow-Safe Fee Math (`internal/txengine/state.go`):** Upgraded BPS ceiling division to 128-bit `math/bits`.
7. **Next.js Portal Security (`apps/{customer,admin,merchant}-portal/`):** Blocked `{ demo: true }` in production, removed fail-open `SUPER_ADMIN` / full-permission defaults, stripped client-controlled admin role on real logins, and added full HTTP security headers (`HSTS`, `CSP`, `X-Frame-Options: DENY`, `X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy`).
8. **CI/CD, Helm, Container & DR Hardening (`.github/workflows/cd.yml`, `deploy/helm/.../migration-job.yaml`, `Dockerfile`, `deploy/scripts/pg-backup-restore-test.sh`):** Fixed broken prod values/namespace, removed silent false-success, hardened migration job, added `apk upgrade --no-cache`, and enforced all 5 DB invariants in the backup-restore script.
9. **Audit Regression Tests (`internal/financial/audit_scenarios_test.go`, `internal/txengine/audit_scenarios_test.go`, `internal/payments/audit_scenarios_test.go`):** Added automated regression coverage for Scenarios A, C, D, G, H, I, J and fee overflow.

---

## Prioritized Remediation Roadmap

### P0 — Mandatory Blockers Before Staging-to-Production Promotion (Weeks 1–3)
1. **Wire Production Outbox Relay Daemon & Kafka Sink (`ARCH-01`):** Implement lease-based outbox claiming outside DB transactions, Kafka producer with TLS+SASL/mTLS, `last_error` column, and replayable DLQ.
2. **Refactor `RefundPaymentOrder` to Two-Phase Debit-Before-Refund (`FIN-02`):** Debit/hold wallet and commit `REFUND_PROCESSING` + idempotency before calling external `provider.Refund`.
3. **Complete Cross-Tenant Isolation (`SEC-01`):** Audit and enforce `tenant_id` filtering on `RunSettlementBatch`, `ReconcileProvider`, `txengine.AuthorizeTransaction`/`MarkUnknown`, and all `internal/riskcompliance/workflows.go` endpoints.
4. **Sign/Encrypt Next.js Session Cookies (`SEC-02`):** Replace plaintext cookies with HMAC-SHA256/JWE signed sessions verified in Edge `middleware.ts` or Redis-backed opaque sessions, and add per-page `requirePermission()` checks.
5. **Fix Kubernetes NetworkPolicies & Data Service HA (`SEC-04`, `SEC-05`, `OPS-06`):** Add explicit NetworkPolicies for CNPG (`cnpg.io/cluster: postgres-ha`), Redis HA, Kafka (`strimzi.io/cluster: kafka-ha`), and migration jobs; replace split-brain `redis-ha` with Redis Sentinel/Cluster + TLS + PVCs + PSA `restricted`; configure Strimzi KRaft + mTLS/SCRAM + ACLs; configure CNPG `s3Credentials` (IRSA), multi-AZ anti-affinity, S3 Object Lock (WORM), and KMS CMK encryption; patch dev/staging overlays so they never reference prod Vault/S3 paths.
6. **Publish Signed Immutable Container Images (`OPS-03`):** Add CI build/push + cosign signing + SBOM + Trivy gate for both Go API (migrate to `distroless/static-debian12:nonroot`) and Next.js portals.

### P1 — High-Priority Hardening Before Pilot Launch (Weeks 4–6)
1. **Shard Hot System Accounts (`PERF-01`):** Shard `SYS-1010-{CCY}` and `SYS-4100-{CCY}` to eliminate single-row lock serialization at >100 TPS.
2. **Consolidate Ledger Posting & Eliminate Swallowed Errors (`ARCH-02`, `ARCH-03`):** Route `txengine` and `merchant` ledger mutations through `internal/financial`; propagate all DB/audit/outbox errors; wire inline risk scoring before transfer execution.
3. **Authentication & Privacy Hardening (`SEC-09`, `SEC-10`, `DB-04`):** Tie MFA failures to account lockout; enforce MFA on OIDC login; encrypt KYC documents at rest with HKDF-separated keys; add `statement_timeout`/`lock_timeout` to `pgxpool`; enforce `DATABASE_URL` SSL and Redis TLS in production.
4. **Mobile Security Hardening (`SEC-12`, `SEC-13`):** Enforce HTTPS in release builds, add TLS SPKI pinning, bind biometric auth to hardware Keystore/Keychain keys, enforce biometric lock on `SplashScreen`, and add GoRouter auth redirect + QRIS TLV/CRC-16 validation.
5. **Merchant Reconciliation Fixes (`FIN-05`, `DB-02`):** Validate line currency, evaluate `ProviderStatus`, handle T+1 cutoff via `provider_reference = ANY(...)`, exclude reversed journals from settlements, and scope `journal_transactions.idempotency_key`.
6. **Staging Soak & Cloud PITR Drill (`PERF-04`, `OPS-07`):** Execute a 24-hour staging soak test and a live multi-GB CloudNativePG S3 PITR drill measuring real RTO/RPO; expand `docs/DISASTER_RECOVERY.md` with Vault/KMS key escrow and KYC object-store recovery.

### P2 — Medium/Low Hardening & External Assurance (Weeks 7–10)
1. **Upgrade Next.js to `16.5.3+` (`SEC-16`)** to remediate transitive `postcss <= 8.5.22` advisories; add CSRF `Origin`/`Sec-Fetch-Site` middleware on all `/api/*` routes.
2. **Pin All GitHub Actions to 40-char Commit SHAs & Add IaC Validation (`OPS-03`, `OPS-07`)** (`helm lint`, `kustomize build`, `kubeconform`, `trivy config`).
3. **Statement & Database Polish (`FIN-06`, `DB-03`, `DB-05`, `DB-06`):** Wrap balance/statement reads in `REPEATABLE READ`, enforce `< $4` exclusive end, add composite indexes, and validate `case_evidence.case_id`.
4. **Independent External Verification Gate:** Commission third-party OWASP ASVS L3 / API penetration test, complete live bank/BI-FAST/QRIS/Dukcapil partner certifications, and obtain formal Bank Indonesia / OJK / PPATK regulatory sign-off before enabling real-money traffic.
