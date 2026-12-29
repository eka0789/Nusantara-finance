# API Specification (Phases 1–2)

Machine-readable foundation contract: [openapi.yaml](openapi.yaml) (OpenAPI 3.1). Identity flow details and request examples are in [IDENTITY_API.md](IDENTITY_API.md).

## 1. Conventions

| Topic | Phase 1 rule |
|---|---|
| Base path | `/api/v1` for business APIs. Probes live at `/health/live` and `/health/ready` for orchestrator compatibility |
| Media type | JSON only for request bodies: `application/json` or `application/*+json`; responses are `application/json` |
| Versioning | Major version in the URL path. Breaking changes require a new version; additive fields may be introduced within a version |
| Correlation | Send `X-Request-ID` to correlate; the API returns the accepted or generated ID in the header and `meta.requestId` |
| Responses | Success: `{ "data": ..., "meta": ... }`; failure: `{ "error": ..., "meta": ... }` |
| Time | UTC RFC 3339 timestamps in `meta.timestamp` |
| Request size | Configurable, default 1 MiB (`HTTP_MAX_BODY_BYTES`) |
| Authentication | Phase 1 service metadata remains public; identity routes use short-lived bearer access tokens and server-side session validation |
| Caching | `Cache-Control: no-store` on all Phase 1 responses |
| Error safety | Internal database, Redis, panic, and validation-decoder text is never returned. `error.message` is safe for display; clients branch on `error.code` |

## 2. Envelope and errors

Success:

```json
{
  "data": { "status": "ok", "service": "nusantara-finance-api", "version": "dev" },
  "meta": { "requestId": "6f1f8f47-1a54-4e86-a5df-5ef94e8be5f3", "timestamp": "2026-12-29T04:23:08Z" }
}
```

Failure:

```json
{
  "error": {
    "code": "RATE_LIMITED",
    "message": "Too many requests. Please retry later.",
    "details": { "retryAfterSeconds": 42 }
  },
  "meta": { "requestId": "6f1f8f47-1a54-4e86-a5df-5ef94e8be5f3", "timestamp": "2026-12-29T04:23:08Z" }
}
```

`error.details` is omitted when empty. Stable codes:

| Code | HTTP | When |
|---|---|---|
| `BAD_REQUEST` | 400 | Malformed JSON, empty body, multiple JSON values, unknown field |
| `VALIDATION_ERROR` | 400 | Struct validation failed; details is a list of `{field, message}` sorted by field |
| `ORIGIN_NOT_ALLOWED` | 403 | Request carries an `Origin` not in `HTTP_CORS_ALLOWED_ORIGINS` |
| `NOT_FOUND` | 404 | No route matches |
| `METHOD_NOT_ALLOWED` | 405 | Path exists but method is not registered |
| `PAYLOAD_TOO_LARGE` | 413 | Body exceeds `HTTP_MAX_BODY_BYTES` |
| `UNSUPPORTED_MEDIA_TYPE` | 415 | Request body media type is not JSON |
| `RATE_LIMITED` | 429 | Client exceeded the API rate limit; see `Retry-After` and `details.retryAfterSeconds` |
| `INTERNAL_ERROR` | 500 | Unexpected server failure or panic; no internal detail |
| `SERVICE_UNAVAILABLE` | 503 | Readiness dependency down, or rate limiter unavailable with fail-closed enabled |

## 3. Request correlation and proxy trust

- Valid `X-Request-ID`: one leading `A-Z`, `a-z`, or `0-9`, followed by up to 63 characters from `A-Z`, `a-z`, `0-9`, `.`, `_`, `:`, `-`.
- Missing or invalid values are replaced with a UUID v4.
- Forwarded client IP headers are trusted only from `HTTP_TRUSTED_PROXIES` (IPs or CIDRs). Never configure broad public ranges unless a trusted edge actually overwrites the headers.

## 4. Rate limiting

`/api/v1` is rate limited; health probes are exempt. Defaults: 120 requests per 60 seconds per client IP, shared across replicas through Redis.

Headers on `/api/v1` responses when limiter succeeds:

| Header | Meaning |
|---|---|
| `X-RateLimit-Limit` | Requests allowed in the current window |
| `X-RateLimit-Remaining` | Requests left in the current window, minimum 0 |
| `X-RateLimit-Reset` | Unix timestamp (seconds) when the window expires |
| `Retry-After` | Whole seconds to wait; present on `429` |

When Redis is unavailable:

- `RATE_LIMIT_FAIL_CLOSED=true` (default): `503 SERVICE_UNAVAILABLE`, no limiter internals.
- `RATE_LIMIT_FAIL_CLOSED=false`: request is allowed and a warning is logged.

CORS preflights (`OPTIONS` with an allowed `Origin`) return `204` and do not consume quota.

## 5. Endpoints

### `GET /health/live`

Liveness only. Does not touch PostgreSQL or Redis. Returns `200` whenever the HTTP process can respond.

```json
{
  "data": { "status": "ok", "service": "nusantara-finance-api", "version": "dev" },
  "meta": { "requestId": "...", "timestamp": "..." }
}
```

Typical use: Kubernetes liveness probe, container healthcheck.

### `GET /health/ready`

Runs PostgreSQL and Redis probes concurrently, each bounded by `HEALTH_CHECK_TIMEOUT` (default 2s).

`200` when all dependencies are `up`:

```json
{
  "data": { "status": "ready", "checks": { "postgres": "up", "redis": "up" } },
  "meta": { "requestId": "...", "timestamp": "..." }
}
```

`503 SERVICE_UNAVAILABLE` when any dependency is `down`:

```json
{
  "error": {
    "code": "SERVICE_UNAVAILABLE",
    "message": "Service dependencies are not ready.",
    "details": { "checks": { "postgres": "up", "redis": "down" } }
  },
  "meta": { "requestId": "...", "timestamp": "..." }
}
```

Only `up`/`down` is exposed. Dependency error strings are not returned.

Typical use: readiness probe, load balancer target health, Compose healthcheck, deployment gate.

### `GET /api/v1`

Returns build metadata for the service. Subject to rate limiting.

```json
{
  "data": {
    "service": "nusantara-finance-api",
    "version": "dev",
    "commit": "unknown",
    "buildTime": "unknown",
    "goVersion": "go1.27.5"
  },
  "meta": { "requestId": "...", "timestamp": "..." }
}
```

`version`, `commit`, and `buildTime` are injected at build time. `goVersion` is the toolchain that built the binary.

## 6. CORS

- Allowed origins are exact `scheme://host[:port]` values configured by `HTTP_CORS_ALLOWED_ORIGINS`.
- Wildcards, credentials in the origin, paths, queries, and fragments are rejected at startup.
- Allowed preflight response: `204 No Content` with `Access-Control-Allow-Origin`, `Access-Control-Allow-Methods`, `Access-Control-Allow-Headers`, `Access-Control-Max-Age: 600`, and `Vary: Origin`.
- Allowed simple/actual response adds `Access-Control-Allow-Origin`, `Access-Control-Expose-Headers: X-Request-ID`, and `Vary: Origin`.
- Disallowed origin: `403 ORIGIN_NOT_ALLOWED`, no `Access-Control-Allow-Origin` header.
- Credentials mode is not enabled in Phase 1; browser auth will use bearer tokens rather than cross-site cookies unless a later threat model justifies otherwise.

## 7. Identity and authorization

Phase 2 endpoints are documented in [IDENTITY_API.md](IDENTITY_API.md). Authenticated subject, tenant, roles, and permissions are derived from verified access-token claims and PostgreSQL state. Client-supplied user IDs are accepted only as target resource identifiers on privileged operations and checked against the authenticated permission and tenant scope.

## 8. Future endpoint conventions

Phase 2+ endpoints will extend this contract under `/api/v1`:

- Resource ownership is derived from the authenticated principal, never from a role/user ID sent by the client.
- Financial POST endpoints require an `Idempotency-Key` header and persist the key, request hash, and outcome atomically with the operation.
- List endpoints use opaque cursor pagination and stable ordering.
- Errors keep the same envelope and add domain-specific codes where needed.
- Timeout on an external payment returns a pending/unknown state, never an assumed failure or success.
- API contract tests compare handler behavior with OpenAPI before release.
