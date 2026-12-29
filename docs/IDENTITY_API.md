# Identity and Access Management API (Phase 2)

Base path: `/api/v1/identity`. All responses use the common JSON envelope. Protected calls require `Authorization: Bearer <accessToken>`. Access tokens expire after 15 minutes by default; session revocation is checked against PostgreSQL on each protected request. Refresh tokens are opaque, returned once, and stored only as keyed hashes.

## Public endpoints

| Method and path | Purpose |
|---|---|
| `POST /register` | Create a local account with a 12–1024 byte password; assigns only `CUSTOMER`. |
| `POST /login` | Verify credentials, account lockout and optional TOTP; issue session tokens. |
| `POST /refresh` | Rotate a refresh token. Reuse revokes the associated session and token family. |
| `POST /oidc/challenge` | Obtain a one-use, five-minute nonce before the client starts its OIDC flow. |
| `POST /oidc` | Verify an OIDC ID token against configured issuer discovery keys, audience, signature, expiry and the one-use nonce. |
| `POST /password-reset/request` | Always returns the same response to avoid account enumeration. |
| `POST /password-reset/complete` | Consume a one-use reset token and revoke all sessions. |

Example registration:

```http
POST /api/v1/identity/register
Content-Type: application/json

{"email":"person@example.test","password":"a-long-unique-passphrase"}
```

Example login:

```json
{"email":"person@example.test","password":"a-long-unique-passphrase","deviceLabel":"My phone","deviceFingerprint":"client-generated-stable-random-value"}
```

The device fingerprint is treated as untrusted metadata, hashed with the server pepper, and never used as proof of identity.

## Protected endpoints

| Method and path | Purpose |
|---|---|
| `GET /me` | Return the user bound to the verified token subject. Query/body user IDs are ignored. |
| `POST /logout` | Revoke the current session, or a session owned by the same user. |
| `GET /sessions` | List only sessions belonging to the authenticated user. |
| `DELETE /devices/{deviceID}` | Revoke an owned device and its sessions. |
| `POST /mfa/enroll` | Generate a TOTP secret; show it once to the authenticated user. |
| `POST /mfa/confirm` | Verify and activate TOTP. Replayed time steps are rejected. |
| `POST /roles/assign` | Create a pending maker-checker approval. Self-assignment is rejected. |
| `GET /permissions` | List the permission catalog for an authorized permission manager. |
| `POST /permissions/grant` | Create a pending maker-checker permission grant. |
| `POST /approvals/{approvalID}/decision` | Approve/reject with a different authorized checker. |

## Security and operational rules

- Local passwords use Argon2id (`m=65536 KiB`, `t=3`, `p=2`) with a unique random salt. Passwords shorter than 12 bytes are rejected.
- Access tokens use HS256 with issuer and audience validation. Refresh token hashes use HMAC-SHA-256 with a separate pepper.
- Five failed password checks lock an account for 15 minutes by default. Login, registration, reset and OIDC endpoints are Redis-throttled by client IP and operation.
- Roles are seeded with least-privilege permission mappings: `CUSTOMER`, `MERCHANT`, `SUPPORT_AGENT`, `KYC_ANALYST`, `OPERATIONS`, `FINANCE`, `RISK_ANALYST`, `COMPLIANCE_OFFICER`, `BRANCH_MANAGER`, `ADMIN`, `SUPER_ADMIN`, and `AUDITOR`.
- Authorization defaults to deny. Permission checks bind a principal to its tenant; data handlers must additionally check resource ownership or an explicit resource permission before operating on IDs.
- Role grants are pending until a distinct checker approves them. Audit events are append-only.
- `SUPER_ADMIN` grants and permission-catalog changes are platform-wide and require a global principal; tenant-scoped principals cannot grant platform super-administrator access or mutate global role-permission mappings.
- MFA secrets are AES-GCM encrypted at rest. Configure a stable, independent `IDENTITY_MFA_ENCRYPTION_KEY`; losing it makes enrolled MFA secrets unreadable.
- Enabling MFA is one-way in this phase. An already-enabled factor cannot be replaced from an ordinary authenticated session; a verified recovery flow is required before factor reset is added.
- Set `OIDC_ISSUER` to an HTTPS provider issuer and `IDENTITY_AUDIENCE` to the client ID. OIDC is disabled when no issuer is configured.
- Reset tokens are short-lived, single-use and stored as keyed hashes. The HTTP endpoint deliberately never returns the raw token, and no email/SMS delivery adapter is configured in this repository yet, so password recovery delivery is not operational until a provider is connected.

## Required configuration

`IDENTITY_JWT_SECRET` (at least 32 bytes), `IDENTITY_TOKEN_PEPPER` (at least 16 bytes), and `IDENTITY_MFA_ENCRYPTION_KEY` must be independent production secrets. Do not reuse the development placeholders from `.env.example`.
