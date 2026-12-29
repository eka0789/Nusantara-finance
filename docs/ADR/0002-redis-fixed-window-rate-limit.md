# ADR 0002: Redis fixed-window rate limiting, hashed subjects, fail-closed default

- Status: Accepted
- Date: 2026-12-29
- Phase: 1

## Context

The API must limit abusive traffic consistently across horizontally scaled replicas. In-memory counters do not share state and reset on deploy. Redis is already required for future caching and locking. Client IP addresses are personal data and should not appear directly in Redis keys. The system is high-security; silently dropping rate protection during a Redis outage needs an explicit decision.

## Decision

1. Implement a Redis-backed fixed-window limiter using one atomic Lua script per request: increment counter, set expiry at window start, repair missing expiry, return count and TTL.
2. Hash subjects with SHA-256 before building keys: `RATE_LIMIT_KEY_PREFIX + hex(SHA-256(subject))`. Phase 1 subject is `ip:<client address>`.
3. Return standard rate-limit headers and `429 RATE_LIMITED` with retry information.
4. Apply the limiter only to `/api/v1`; health probes are exempt.
5. Default to fail-closed on limiter errors (`RATE_LIMIT_FAIL_CLOSED=true`), returning `503` without internal details. Fail-open is permitted only through explicit configuration.
6. Trust forwarding headers only from configured `HTTP_TRUSTED_PROXIES`; otherwise use the direct peer address.

## Consequences

- All replicas share quota through Redis; no sticky sessions are required.
- Fixed window allows bursts at window boundaries. This is acceptable for Phase 1 abuse protection and can be replaced by sliding-window/token-bucket implementation behind the same `Limiter` interface.
- Redis stores opaque hashed keys, not plain IP addresses.
- A Redis outage blocks `/api/v1` under default configuration while liveness stays healthy and readiness reports not-ready. Operators can consciously choose availability over limiting.
- Phase 1 limits per IP; NAT users share quota and distributed abusers can rotate IPs. Authenticated user/merchant limits are added with Phase 2 without removing IP protection on unauthenticated routes.

## Alternatives considered

- **In-memory token bucket:** rejected because limits differ per replica and reset on restart.
- **Read-then-write Redis counter in Go:** rejected due to race conditions; atomic Lua is simpler and correct.
- **Fail-open default:** rejected for a financial platform because a Redis failure would silently remove an abuse control. Explicit fail-open remains available for environments that accept the trade-off.
- **Plain IP Redis keys:** rejected to minimize stored personal data and avoid noisy keys.
- **Database-based rate limiting:** rejected due to write amplification and coupling with the financial system of record.
