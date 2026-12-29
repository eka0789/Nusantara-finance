# ADR 0003: Standard response envelope, safe errors, fixed middleware order

- Status: Accepted
- Date: 2026-12-29
- Phase: 1

## Context

Financial APIs need predictable client contracts, traceable errors, and no leakage of database or infrastructure details. Middleware order changes behavior: for example, CORS after rate limiting would let preflights consume quota, and recovery before request logging would lose correlation IDs. Ad hoc handler responses would drift across teams.

## Decision

1. Every JSON response uses an envelope: `data` + `meta` on success; `error` + `meta` on failure. `meta` carries `requestId` and UTC timestamp.
2. Errors use stable string codes and safe messages. `httpx.AppError` carries optional safe details and an internal cause. Unknown errors and panics become `INTERNAL_ERROR`; causes are logged, never returned.
3. Middleware order is: Request ID -> Request Logger -> Recovery -> Security Headers -> CORS -> Router -> (API group) Rate Limit -> Handler.
4. JSON request bodies go through a shared decoder that enforces JSON media type, byte limit, single value, no unknown fields, and validator tags. Validation details are sorted field/message pairs.
5. Health probes return the same envelope and expose only dependency `up`/`down` states.
6. Request logs omit query strings, headers, bodies, tokens, and user PII.

## Consequences

- Clients can implement one parser and branch on `error.code`.
- Internal refactors and database changes do not change client-visible error text.
- Every response, including 404/405/429/500, has a correlation ID and security headers.
- Handler authors must return safe `AppError` values; raw `c.JSON` error bodies are not permitted in reviewed code.
- Preflight requests and health probes bypass the limiter as intended.
- Panics after a response has started cannot replace the partial response; handlers should complete response construction before writing.

## Alternatives considered

- **Plain resource JSON without envelope:** rejected because metadata and error shape would diverge and headers alone are easy for clients to miss.
- **Problem Details (RFC 9457):** viable, but the project requires its own stable codes and existing envelope convention; adopting it later would be a versioned contract change.
- **Recovery as the outermost middleware:** rejected because panic logs would lack request IDs and request-scoped logger context.
- **Global request validation via Gin's default binder:** rejected because default errors can reflect decoder text and do not enforce unknown-field/trailing-data rules as needed.
