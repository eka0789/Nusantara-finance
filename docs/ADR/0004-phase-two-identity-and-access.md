# ADR 0004: Phase 2 identity and access management

- Status: Accepted for the Phase 2 foundation
- Date: 2026-12-29

## Context

The service needs local customer registration and login, optional OIDC federation, short-lived access tokens, revocable sessions, MFA, least-privilege authorization, and auditable privileged changes. No identity provider or email/SMS delivery service is currently provisioned.

## Decision

- Local passwords use Argon2id with a random 16-byte salt and encoded parameters. Accounts federated only by OIDC have no local password hash.
- OIDC ID tokens are verified through the configured issuer's discovery/JWKS metadata, client audience, signature, expiry, verified email, and a server-issued one-use five-minute nonce. Existing local accounts are not silently linked by email.
- Access tokens are HS256 JWTs with an issuer, audience, subject, session ID, tenant ID, and short expiry. Protected requests also check the session row, allowing prompt revocation.
- Refresh tokens are random opaque values. Only keyed HMAC digests are persisted. Each refresh consumes its parent token; reuse revokes the session and the whole token family.
- TOTP secrets are AES-GCM encrypted at rest. Each accepted step is recorded to reject replay.
- Role and permission assignments are separate from users and require distinct maker/checker approval. Permission evaluation defaults to deny and checks the server-derived principal and tenant.
- Security events are written to an append-only audit table.

## Consequences and follow-up

- Production must provide stable independent signing, pepper, and MFA encryption secrets through a secret manager.
- No external OIDC issuer or reset-message delivery provider is configured here. OIDC requires `OIDC_ISSUER`; password-reset HTTP delivery remains unavailable until an email/SMS adapter is added.
- A later domain module must call the resource authorization helper with ownership and tenant values loaded from PostgreSQL; it must not authorize from request-supplied role/user claims.
- A full OAuth authorization-code flow, email verification, recovery codes, and password-reset delivery worker remain follow-up work.
