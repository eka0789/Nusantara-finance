# Security

## 1. Position and scope

Nusantara Finance is a high-security financial system in progress. This document separates **controls implemented and tested in Phase 1** from **controls required before any real-money or customer-data launch**. Nothing in Phase 1 represents a licensed banking or payment service.

## 2. Controls implemented in Phase 1

### Network and edge

- PostgreSQL and Redis ports in Compose bind to `127.0.0.1` only. They are not published on a public interface.
- Production API start rejects `DB_SSLMODE=disable` when discrete database settings are used.
- `HTTP_TRUSTED_PROXIES` is empty by default. Forwarded client IP headers are honored only from explicitly configured IPs/CIDRs; proxy configuration is validated at startup.
- CORS allows exact configured origins only. Wildcards, paths, embedded credentials, and non-HTTP(S) schemes are rejected. Preflights from disallowed origins get `403`.
- Security headers on all responses: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, restrictive `Content-Security-Policy`, `Permissions-Policy`, `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy`, `X-Permitted-Cross-Domain-Policies`, `Cache-Control: no-store`.
- `Strict-Transport-Security` is emitted only when `APP_ENV=production`; TLS termination is expected at a trusted edge.

### Application and API

- JSON request binding requires a JSON media type, enforces a body byte limit with `http.MaxBytesReader`, rejects unknown fields, rejects multiple JSON values, and validates struct tags. Raw decoder errors are not reflected to clients.
- Unknown errors and panics become generic `500 INTERNAL_ERROR`. Internal error causes, SQL, driver text, and panic values are never in responses.
- Panic logs contain panic type and stack, not the panic value.
- Request ID input is validated against a strict 64-character pattern; invalid values are replaced, preventing log/header injection through that input.
- Access logs omit query strings, headers, bodies, cookies, tokens, and user PII.
- Redis fixed-window limiter runs as one atomic Lua script. Keys hash the subject; raw client IPs are not stored as Redis key names.
- Limiter failure returns `503` without leaking Redis details when fail-closed is enabled (default).
- `404`, `405`, and all middleware errors use the same safe error envelope.
- Health probes expose only `up`/`down`, not dependency error strings.
- No default credentials are embedded in Go code. Compose requires `POSTGRES_PASSWORD` and `REDIS_PASSWORD`; `.env` is gitignored.

### Containers and configuration

- Multi-stage image contains only two static binaries and runtime certificates/timezone data.
- Runtime runs as non-root UID/GID `10001`.
- Compose API and migration containers use read-only root filesystem, `tmpfs` for `/tmp`, `cap_drop: ALL`, and `no-new-privileges`.
- API and migration jobs do not require Linux capabilities.
- Production forbids `DB_AUTO_MIGRATE=true`.
- Migration CLI refuses `down` in production without the explicit `-allow-production` flag.
- Configuration validation aggregates errors without echoing password values.
- Redis TLS (`REDIS_TLS=true` or `rediss://`) and PostgreSQL SSL modes are supported.

### Supply chain and CI

- Dependency versions resolved in `go.sum`; direct dependencies are current maintained releases at implementation time.
- CI runs formatting, `go vet`, race-enabled unit and integration tests, binary build, `govulncheck`, and a container build.
- Dependencies are not added for unused future features (for example Kafka/OpenTelemetry clients are deferred).

## 3. Controls required before production or real-money use

These are **not yet implemented** and are release gates, not optional ideas.

| Area | Required control |
|---|---|
| Authentication | OIDC/OAuth 2.1-compatible provider or vetted identity implementation, MFA, short-lived access tokens, refresh rotation/revocation, session/device management, login throttling and lockout, secure reset |
| Authorization | Granular permissions, default deny, resource ownership checks, tenant boundaries, branch/organization scope, separation of duties, maker-checker, no trust in client-supplied role/user IDs |
| Web/API protection | TLS 1.2+ at the edge, WAF, DDoS protection, bot controls, request smuggling normalization at ingress, rate limits by user/merchant in addition to IP |
| CSRF | Not required for stateless bearer-token APIs with no cookies; required controls if browser sessions/cookies are introduced |
| Secrets | Vault or cloud secret manager, workload identity, rotation, break-glass procedure, no secrets in images, Git, logs, or build arguments |
| Encryption | TLS in transit; disk/volume encryption at rest; field-level encryption for identity numbers, KYC data, contact data as required; KMS-managed keys and rotation |
| PII and logs | Data classification, masking in admin/support tools, log scrubbing, retention limits, DSAR/erasure procedures consistent with financial record retention laws |
| File uploads | Size/type validation, antivirus/malware scanning, quarantine, signed short-lived URLs, separate object storage, no public buckets |
| Webhooks | Signature verification, timestamp tolerance, replay prevention, secret rotation, idempotent processing, allowlisted egress/ingress |
| Financial controls | Ledger invariants enforced by PostgreSQL, immutable posted records, idempotency, concurrency locks, transaction limits, authorization inside the posting transaction, reconciliation |
| Audit | Append-only audit trail, tamper resistance, monitored privileged actions, retention per regulation, alerting |
| AppSec testing | SAST, dependency scanning beyond Go modules, secret scanning, container image scanning, DAST, API fuzzing, authorization/IDOR tests, penetration test before launch |
| Resilience | Redis/PostgreSQL HA, backup encryption, point-in-time recovery, tested restores, incident response, on-call runbooks |
| Fraud/AML | Risk engine with explainable reasons, velocity checks, device risk, case management, suspicious activity reporting workflow, human review for high-risk actions |
| AI governance | AI never independently authorizes unrestricted financial transactions; high-risk decisions require explicit policy, human review, and preserved evidence |

## 4. Sensitive data rules

Never log, return in errors, or commit:

- Passwords, one-time codes, access tokens, refresh tokens, session secrets, API keys, private keys.
- Full identity numbers, full card numbers, CVV, full bank account numbers where not required.
- KYC document contents or raw images.
- Database/Redis URLs containing passwords.

Phase 1 follows these rules for its own code and tests. Future modules must add redaction tests for their log and error paths.

## 5. Threat scenarios relevant to Phase 1

| Scenario | Current behavior |
|---|---|
| Attacker spoofs `X-Forwarded-For` to bypass IP limit | Ignored unless source is in configured trusted proxies |
| Attacker floods `/api/v1` | Redis fixed window returns `429` with retry hint |
| Redis is made unavailable | Readiness is `503`; `/api/v1` returns `503` under default fail-closed; liveness stays `200` |
| Malicious `X-Request-ID` contains CRLF/oversized content | Rejected; UUID generated |
| Panic contains sensitive data in its string | Only panic type and stack are logged; generic `500` returned |
| Oversized or polymorphic JSON body | `413`/`400`; unknown fields rejected; max body applies to declared and streamed bodies |
| Browser from unapproved origin reads API | No `Access-Control-Allow-Origin`; disallowed origin gets `403` |
| SQL error exposes schema/host in response | Converted to generic `500 INTERNAL_ERROR`; cause only in server logs |
| Compose credentials accidentally committed | `.env` ignored; only local placeholder template is committed; Compose requires values |
| Container escape through root or Linux capabilities | Non-root UID, read-only filesystem, all capabilities dropped, `no-new-privileges` |
| Malicious migration deletes domain data on rollback | Foundation rollback uses `DROP SCHEMA` without `CASCADE`; later migration rollback must be reviewed and tested |

## 6. Security verification in Phase 1

- Unit tests cover request ID sanitization, CORS allow/deny, security headers, rate-limit responses, limiter failure modes, panic recovery, error redaction, payload limits, and production config guards.
- Integration tests cover failed readiness without leaking driver errors, real Redis rate limiting, and hashed limiter keys.
- CI runs `govulncheck ./...` and builds the container image.
- No SAST/DAST or container scanner is configured yet; they are required before launch.

## 7. Reporting

Report suspected vulnerabilities privately to the project security owner. Do not include real customer data, production credentials, or exploit details in public issues. This document does not define a bug bounty.
