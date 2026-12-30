# Nusantara Finance — Independent Security Audit

**Audit Date:** 2026-12-30  
**Scope:** Categories 8 (Authentication), 9 (Authorization), 10 (API Security), 11 (Data Privacy), 15 (Frontend Security), 16 (Mobile Security), and 17 (Infrastructure Security).

> **Compliance Disclaimer:** This engineering audit does NOT constitute an independent third-party penetration test, ISO 27001 / PCI-DSS certification, or Bank Indonesia / OJK / PPATK regulatory sign-off.

---

## Summary of Security Findings

| ID | Severity | Category | Summary | Status |
| :--- | :--- | :--- | :--- | :--- |
| SEC-01 | **CRITICAL** | 9. Authorization | Systemic cross-tenant IDOR across privileged routes (`RevokeSession`, `GetLedgerAccount`, `ReverseJournal`, `RefundPaymentOrder`, `ensureMerchantAccess`, `RunSettlementBatch`, `ReconcileProvider`, `txengine`/`riskcompliance` workflows) | **PARTIALLY FIXED** (core identity/ledger/payments/merchant fixed; batch & risk workflows P0) |
| SEC-02 | **CRITICAL** | 15. Frontend | Unsigned plaintext session/role/permission cookies across all 3 Next.js portals with fail-open `SUPER_ADMIN` defaults | **PARTIALLY FIXED** (fail-open defaults removed; HMAC/JWE cookie signing P0) |
| SEC-03 | **CRITICAL** | 15. Frontend | Ungated `{ demo: true }` auth bypass in production & client-controlled `body.role` escalation on real admin login | **FIXED** (blocked in `NODE_ENV=production`; client role ignored on real logins; fail-closed on missing `accessToken`) |
| SEC-04 | **CRITICAL** | 17. Infra | `default-deny-all` NetworkPolicy blocks CNPG, Redis, Kafka, and migration jobs due to missing service policies & mismatched operator labels | **OPEN (P0)** |
| SEC-05 | **CRITICAL** | 17. Infra | `redis-ha` StatefulSet is split-brain (no Sentinel/Cluster), lacks TLS & PVCs, violates PSA `restricted`, passes password via CLI args | **OPEN (P0)** |
| SEC-06 | **HIGH** | 9. Authorization | Cross-user IDOR via globally scoped idempotency keys (`DebitWallet`, `Transfer`, `CreateInternalTransfer`) | **FIXED** + Regression Tested (`internal/financial/audit_scenarios_test.go`) |
| SEC-07 | **HIGH** | 9. Authorization | Merchant team privilege escalation (`CASHIER`/`DEVELOPER` could add `OWNER` and mint API credentials) | **FIXED** (`ensureMerchantAccess` enforces `OWNER` for `manage=true`) |
| SEC-08 | **HIGH** | 10. API Security | Rate limiting mounted only on `GET /api/v1` and 7 unauth identity routes; missing on all authenticated & webhook routes | **FIXED** (`middleware.RateLimit` mounted globally on `/api/v1` group in `internal/app/router.go`) |
| SEC-09 | **HIGH** | 8. Authentication | Failed MFA attempts not tied to account lockout; `OIDCLoginWithNonce` bypasses local MFA | **OPEN (P1)** |
| SEC-10 | **HIGH** | 11. Data Privacy | `customer.MockProvider{}` wired unconditionally in production; plaintext KYC files on disk; key reuse across AES-GCM/Argon2/HMAC | **PARTIALLY FIXED** (`MockProvider` gated on `!cfg.App.IsProduction()`; envelope encryption & HKDF key separation P1) |
| SEC-11 | **HIGH** | 15. Frontend | Missing HTTP security headers (`HSTS`, `CSP`, `X-Frame-Options`, `X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy`) | **FIXED** (added to all 3 `next.config.ts`) |
| SEC-12 | **HIGH** | 16. Mobile | Cleartext `http://10.0.2.2:18080` default `API_BASE_URL` and no TLS certificate/SPKI pinning | **OPEN (P1)** |
| SEC-13 | **HIGH** | 16. Mobile | Client-side boolean biometric auth without hardware Keystore/Keychain binding; bypassed on `SplashScreen` | **OPEN (P1)** |
| SEC-14 | **HIGH** | 17. Infra | 13 HIGH OS CVEs in `alpine:3.23.8` runtime image; Strimzi Kafka missing auth/ACL & invalid KRaft spec; Kustomize overlays inherit prod Vault/S3 paths | **PARTIALLY FIXED** (`apk upgrade --no-cache` added to `Dockerfile`; distroless migration & K8s fixes P0/P1) |
| SEC-15 | **MEDIUM** | 9 / 10 / 15 / 16 | Maker-checker self-approval gaps (`customer.Review`, `merchant.VerifyMerchant`), `DATABASE_URL` SSL bypass, Next.js CSRF `Origin` check, Flutter unguarded deep-links & plaintext password in MFA state | **OPEN (P2)** |
| SEC-16 | **LOW** | 8 / 15 | Non-constant-time TOTP string compare (`VerifyTOTP`), Next.js transitive `postcss <= 8.5.22` (1 HIGH, 1 MODERATE — requires `next@16.5.3+`) | **OPEN (P2)** |

---

## Detailed Critical & High Findings

### [CRITICAL] SEC-01 — Cross-Tenant IDOR Across Privileged Operations
- **Affected Files:** `internal/identity/service.go:265-272`, `internal/payments/settlement_recon.go:17,121,208`, `internal/financial/ledger.go:106,228`, `internal/txengine/workflows.go:53,180`, `internal/merchant/service.go:142,647`, `internal/riskcompliance/workflows.go:21-376`.
- **Root Cause:** Callers passed their own `p.TenantID` into `HasPermission(ctx, p, perm, resourceID, ownerID, p.TenantID)` instead of loading the target resource's `tenant_id` from PostgreSQL first.
- **Business Impact:** A tenant-scoped operator in Tenant A could read, reverse, refund, or revoke resources belonging to Tenant B.
- **Fix Implemented:** Enforced target resource `tenant_id` verification in `identity.RevokeSession`, `financial.GetLedgerAccount`, `financial.ReverseJournal`, `payments.RefundPaymentOrder`, and `merchant.ensureMerchantAccess`. Remaining batch/risk endpoints require tenant-filtered queries or platform-principal restriction before multi-tenant launch.

### [CRITICAL] SEC-02 & SEC-03 — Next.js Session Forgery & Ungated Production Demo Bypass
- **Affected Files:** `apps/{admin,customer,merchant}-portal/src/app/api/auth/login/route.ts`, `src/lib/session.ts`, `src/middleware.ts`.
- **Root Cause:** Plaintext unsigned cookies with fail-open `"SUPER_ADMIN"` / full-permission defaults, `{ demo: true }` accepted in production, and client-controlled `body.role` trusted on real admin logins.
- **Fix Implemented:** Blocked `{ demo: true }` in `NODE_ENV === "production"` (`403`), removed demo-token fallback on missing `accessToken` (`502`), stripped client-controlled `body.role` on real admin logins, and replaced fail-open defaults with fail-closed empty permissions. **Remaining P0:** Sign/encrypt session cookies with HMAC-SHA256/JWE verified in Edge middleware or switch to Redis-backed opaque sessions.

### [HIGH] SEC-06, SEC-07, SEC-08 — Idempotency IDOR, Merchant Role Escalation & Global Rate Limiting
- **Fix Implemented & Verified:**
  - Idempotency scopes in `internal/financial/transfers.go` and `internal/txengine/engine.go` are now bound to `p.UserID` (`wallet.debit:<uid>`, `transactions.transfer:<uid>`, `txengine.transfer:<uid>`).
  - `internal/merchant/service.go` (`ensureMerchantAccess`) now queries `merchants.merchant_users.role` and requires `OWNER` when `manage == true`.
  - `internal/app/router.go` now mounts `middleware.RateLimit` on the entire `/api/v1` group.

---

## Verified Strong Controls
- **JWT Validation:** HS256 algorithm pinned via `jwt.WithValidMethods`, `iss`/`aud`/`exp`/`nbf` validated, plus live PostgreSQL session & active-user validation on every request (`internal/identity/security.go`, `service.go`).
- **Refresh Token Rotation:** Row-locked one-time rotation with automatic full-session revocation on reuse detection.
- **Password Hashing:** Argon2id (`64 MiB`, `t=3`, `p=2`) with constant-time compare and dummy-hash timing protection.
- **Input & Error Hygiene:** `DisallowUnknownFields()`, `MaxBytesReader`, exact-origin CORS, panic recovery & safe error stripping, zero token/body logging in access logs, zero `dangerouslySetInnerHTML`/`eval` sinks in web portals.
- **Webhook Integrity:** Constant-time HMAC-SHA256 over `<timestamp>.<rawBody>`, `±5m` replay window, and DB `UNIQUE(provider_code, event_id)`.
