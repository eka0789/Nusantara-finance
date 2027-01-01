# Hasura GraphQL Layer (Read Model, Actions, Event Triggers)

Nusantara Finance exposes its PostgreSQL source of truth through **Hasura GraphQL Engine v2.51.11**. GraphQL is a **read model**: every tracked table is SELECT-only, authentication is delegated to the Go API, every write is a Hasura **Action** handled by the existing Go domain services, and the transactional outbox is observed by an **Event Trigger** that calls back into the Go API.

This document covers architecture, roles and permissions, Actions, Event Triggers, authentication, configuration/secrets, local and Kubernetes/Helm delivery, verification evidence, and the **Hasura V2 to V3 metadata migration** guide.

| Item | Value |
| :--- | :--- |
| Engine | `hasura/graphql-engine:v2.51.11` (self-hosted Hasura v2, OSS) |
| Metadata CLI image | `hasura/graphql-engine:v2.51.11.cli-migrations-v3` |
| Metadata format | `version: 3` (`config.yaml` v3, `metadata/version.yaml: version: 3`) |
| Source name | `default` (PostgreSQL, same database as the application) |
| Bridge endpoints (Go) | `GET /internal/hasura/auth`, `POST /internal/hasura/actions`, `POST /internal/hasura/events` |
| Migration | `migrations/000009_hasura_bridge.up.sql` (`platform.event_trigger_deliveries`) |
| Generator | `deploy/hasura/generate.mjs` -> `deploy/hasura/project/` (69 files) |
| Tracked tables | 58 (403 role SELECT permissions, 0 insert/update/delete permissions) |
| Actions | 12 (`register`, `login`, `requestPasswordReset`, `completePasswordReset`, `createTransfer`, `authorizeTransaction`, `reverseTransaction`, `assignRole`, `decideApproval`, `onboardMerchant`, `verifyMerchant`, `collectPayment`) |
| Event Triggers | 1 (`outbox_event_created` on `INSERT` into `platform.outbox_events`) |

---

## 1. Architecture

```mermaid
flowchart LR
    C["Client (JWT bearer)"] -->|"GraphQL /v1/graphql"| H["Hasura v2.51.11"]
    C -->|"REST /api/v1 (unchanged)"| A["Go API (source of truth)"]
    H -->|"GET auth webhook (Authorization, X-Hasura-Role)"| A
    H -->|"SELECT (hasura role permissions)"| P[("PostgreSQL 16<br/>nusantara_finance + hdb_catalog")]
    H -->|"Action webhook + X-Nusantara-Action-Secret"| A
    H -->|"Event Trigger + X-Hasura-Event-Secret"| A
    A -->|"domain services: ledger, txengine, identity, merchant"| P
    P -->|"outbox INSERT"| H
```

Design rules enforced by `deploy/hasura/generate.mjs` and the Go bridge:

1. **No direct table writes from GraphQL.** Only `select_permissions` are generated. Hasura never gets `insert_permissions`, `update_permissions`, `delete_permissions`, or `*_permissions` for functions. Inserts/updates happen exclusively through Actions and the Go services, preserving double-entry ledger invariants, maker-checker approvals, limits, idempotency, and audit trails.
2. **Authentication stays in Go.** Hasura uses webhook auth. The Go auth hook validates the signed JWT *and* confirms the server-side session is still active (`identity.sessions` not revoked/expired and `identity.users.status = 'active'`). Revoking a session immediately invalidates both GraphQL reads and Actions.
3. **Least-privilege default role.** Roles come from `identity.user_roles` / `identity.roles` in PostgreSQL, not from token claims. A multi-role user gets the least-privileged held role unless they explicitly request a role they hold via `X-Hasura-Role`; requesting a role they do not hold returns `401`.
4. **Sensitive columns are never granted.** Password hashes, normalized email lookup keys, encrypted PII, private document object keys, IP/device hashes, device fingerprints, raw provider callback payloads, and SAR narrative/evidence fields are excluded per role. Identity secrets (refresh tokens, MFA secrets, OIDC identities, password reset tokens, API credentials, dead-letter events, idempotency records) are not tracked at all.
5. **Secrets never live in metadata.** Action and Event webhook secrets are referenced with `value_from_env`; the admin secret is supplied through environment variables to Hasura and the apply job only.

---

## 2. Authentication Webhook

Hasura is configured with:

```
HASURA_GRAPHQL_AUTH_HOOK=http://api:8080/internal/hasura/auth
HASURA_GRAPHQL_AUTH_HOOK_MODE=GET
```

Note: `HASURA_GRAPHQL_UNAUTHORIZED_ROLE` is **not** set. In Hasura v2 that option is rejected together with an auth hook. Instead, when a request carries no `Authorization` header the Go auth hook itself returns the `anonymous` role session. Requests that carry a credential which fails validation get HTTP 401 from the hook and are rejected by Hasura.

Hasura's webhook mode decodes the hook response as a **flat map of string values** and expects the effective role in `x-hasura-role`. The Go hook therefore returns:

| Request | HTTP | Response body |
| :--- | :---: | :--- |
| No `Authorization` header | 200 | `x-hasura-role=anonymous`, `x-hasura-default-role=anonymous`, `x-hasura-allowed-roles=anonymous` |
| Non-Bearer / empty Bearer | 401 | `{"error":"malformed authorization header"}` |
| Invalid, expired, or revoked token/session | 401 | `{"error":"invalid or expired session"}` |
| Valid token | 200 | `x-hasura-role`, `x-hasura-user-id`, `x-hasura-session-id`, `x-hasura-default-role`, `x-hasura-allowed-roles` (comma-separated), optional `x-hasura-tenant-id` |
| Valid token + `X-Hasura-Role` not held by the user | 401 | `{"error":"requested role is not assigned to this user"}` |
| Valid token + held `X-Hasura-Role` | 200 | `x-hasura-role=<requested>`, `x-hasura-default-role=<least privileged>` |

Role name mapping: the Hasura role name `admin` is reserved by Hasura for admin-secret requests, and configuring permissions for it makes metadata inconsistent. The platform `ADMIN` role is therefore exposed as **`platform_admin`**; `SUPER_ADMIN` keeps `super_admin`. All other roles are lower-cased database codes.

Actions do **not** trust `x-hasura-role` from the client/session variables. `principalFromSession` rebuilds the principal from `x-hasura-user-id` + `x-hasura-session-id` and re-checks `SessionActive`; domain services reload permissions from PostgreSQL.

---

## 3. Roles and Permission Matrix

Hasura roles: `anonymous`, `customer`, `merchant`, `support_agent`, `kyc_analyst`, `operations`, `finance`, `risk_analyst`, `compliance_officer`, `branch_manager`, `auditor`, `platform_admin`, `super_admin`.

- **`anonymous`** has no table permissions at all. It can only execute the four unauthenticated Actions (`register`, `login`, `requestPasswordReset`, `completePasswordReset`).
- **`customer` and `merchant`** are strictly self-scoped through Hasura row filters (`X-Hasura-User-Id`), including nested relationship filters:
  - `customers.profiles/addresses/kyc_cases/kyc_history/documents/consents` -> `user_id = X-Hasura-User-Id`
  - `accounts.accounts`, `accounts.wallets` -> `owner_user_id`; `accounts.account_holders` -> `user_id`
  - `transactions.transactions/transfers` -> `initiated_by`; `transaction_state_history` -> `transaction.initiated_by`
  - `payments.payment_orders` -> `initiated_by`; `payments.virtual_accounts` -> `order.initiated_by`
  - `merchants.merchants` -> `owner_user_id`; `merchants.merchant_users` -> `user_id`
  - Merchant transaction/settlement rows -> `merchant.owner_user_id` (customer) or `merchant.merchant_users.user_id` (merchant)
  - `identity.user_roles`, `identity.sessions` -> own rows only
  - `ledger.ledger_accounts` -> `owner_user_id`
- **Staff roles** are cross-tenant operators matching the seed RBAC in the Go API. Tenant-scoped filtering for staff (using `x-hasura-tenant-id` / tenant membership) is **not** implemented in Hasura permissions; it remains a documented follow-up gate for multi-tenant production operation.
- **`platform_admin` / `super_admin`** get broad read access and the same read-only constraint as everyone else; they are the only roles allowed to execute `assignRole` / `decideApproval`.
- **`auditor`** gets read-only access to audit/ledger/identity/outbox data with limited columns on SARs (no `narrative`/`evidence_references`), and never gets operational Actions.
- **`finance` / `operations`** get settlement, reconciliation, ledger, and account data needed for operations; they cannot read `platform.outbox_events` or `platform.event_trigger_deliveries`.

### Hidden columns (never granted to any role)

| Table | Hidden columns |
| :--- | :--- |
| `identity.users` | `password_hash`, `email_normalized` |
| `identity.sessions` | `ip_hash`, `user_agent_hash`, `device_id` |
| `customers.profiles` | `full_name_ciphertext`, `date_of_birth_ciphertext`, `identity_number_ciphertext`, `identity_number_hash` |
| `customers.addresses` | `address_ciphertext` |
| `customers.documents` | `object_key` |
| `customers.consents` | `ip_hash` |
| `payments.provider_callbacks` | `payload`, `last_error` |
| `risk.risk_events` | `device_id` |
| `compliance.suspicious_activity_reports` | `payload_sha256`, `adapter_code`, `adapter_version`, `schema_version`; `narrative`/`evidence_references` only for `compliance_officer`, `platform_admin`, `super_admin` (auditor receives an explicit non-narrative column list) |
| `audit.events` | `ip_hash` |

### Tracked tables and explicit exclusions

58 tables are tracked (see `deploy/hasura/project/metadata/databases/default/tables/`). The following tables are deliberately **not tracked**: `identity.devices`, `identity.mfa_challenges`, `identity.mfa_secrets`, `identity.oidc_challenges`, `identity.oidc_identities`, `identity.password_resets`, `identity.refresh_tokens`, `merchants.api_credentials`, `payments.dead_letter_events`, `platform.idempotency_records`, `risk.case_evidence`.

Relationships are defined manually in the generator (object + array) for the key foreign-key and logical links: users/owners/initiators/makers/checkers, customer profile graph, accounts/wallets/holders/limits, transactions/state history/transfers/journals/entries/reversals, ledger accounts/currencies/balance projections, payment orders/providers/QR/VA/callbacks, merchants/merchant users/transactions/settlements/schedules, reconciliation statements/reports/runs/items/exceptions, risk rules/events/decisions/alerts/cases, compliance screening/SARs, approvals, audit events.

### Permission review workflow

The permission matrix is code in `deploy/hasura/generate.mjs` (`TABLES`, `COLUMNS`, `RELATIONSHIPS`, `ACTIONS`). Edit the generator, regenerate, and commit both generator and generated project:

```sh
node deploy/hasura/generate.mjs          # regenerate deploy/hasura/project
node deploy/hasura/generate.mjs --check  # verify no drift (also run in CI)
```

The generator fails fast if a permission refers to an unknown column, grants a hidden column, gives `anonymous` table access, duplicates a role permission, or names a relationship that collides with a column. The `COLUMNS` map is asserted against the live database by `hasura metadata apply`/`metadata ic list` (metadata consistency check).

---

## 4. Actions

All Actions are synchronous mutations handled by `POST /internal/hasura/actions` with header `X-Nusantara-Action-Secret`. The handler validates the shared secret before parsing the body, decodes the Hasura action envelope, normalizes the argument shape, and dispatches to the Go domain service. Hasura exposes 4xx responses as GraphQL errors with `extensions.code` mapped from Go domain errors (`invalid_credentials`, `account_locked`, `mfa_required`, `invalid_token`, `forbidden`, `conflict`, `invalid_input`, `not_found`, `invalid_transition`, `insufficient_funds`, `account_frozen`, `account_closed`, `limit_exceeded`, `idempotency_conflict`, `already_reversed`, `currency_mismatch`, `maker_checker_conflict`, `merchant_not_verified`, `unauthorized`, `unknown_action`, ...). Unexpected internal errors are logged and returned as a generic 500 `internal_error`.

| Action | Hasura roles | Go call / purpose |
| :--- | :--- | :--- |
| `register` | `anonymous` | `identity.Register` |
| `login` | `anonymous` | `identity.Login` (returns access/refresh token + session id) |
| `requestPasswordReset` | `anonymous` | `identity.StartPasswordReset` (always accepted; delivery via configured notifier) |
| `completePasswordReset` | `anonymous` | `identity.CompletePasswordReset` |
| `createTransfer` | `customer`, `merchant`, `operations`, `branch_manager`, `platform_admin`, `super_admin` | `txengine.CreateInternalTransfer` |
| `authorizeTransaction` | `operations`, `branch_manager`, `platform_admin`, `super_admin` | `txengine.AuthorizeTransaction` |
| `reverseTransaction` | `operations`, `branch_manager`, `platform_admin`, `super_admin` | `txengine.ReverseTransaction` |
| `assignRole` | `platform_admin`, `super_admin` | `identity.AssignRole` (maker step) |
| `decideApproval` | `platform_admin`, `super_admin` | `identity.DecideApproval` (checker step) |
| `onboardMerchant` | `merchant`, `operations`, `platform_admin`, `super_admin` | `merchant.OnboardMerchant` |
| `verifyMerchant` | `operations`, `compliance_officer`, `platform_admin`, `super_admin` | `merchant.VerifyMerchant` |
| `collectPayment` | `merchant`, `operations`, `platform_admin`, `super_admin` | `merchant.CollectPayment` |

Monetary amounts in Action outputs are serialized as decimal strings (GraphQL `String`) so clients never lose precision through JSON numbers. Action metadata handlers use the `__HASURA_API_BASE_URL__` placeholder so the same generated metadata works in Compose (`http://api:8080`) and Kubernetes/Helm (`http://<release>-api:<port>`).

> The action permission list is the Hasura role gate; the Go services independently enforce maker-checker, tenant, ownership, and state-machine rules. For example, a `customer` calling `onboardMerchant` is rejected by the Go RBAC check even if a role configuration were widened by mistake.

---

## 5. Event Trigger and Migration `000009`

Hasura watches `INSERT` on `platform.outbox_events` with Event Trigger `outbox_event_created`:

```
webhook: __HASURA_API_BASE_URL__/internal/hasura/events
header:  X-Hasura-Event-Secret: <value_from_env HASURA_EVENT_SECRET>
retry:   5 retries, 10s interval, 30s timeout
```

The Go handler validates the event secret (distinct from the Action secret), validates the event envelope (`trigger.name = outbox_event_created`, table `platform.outbox_events`, op `INSERT`, and `event_id/aggregate_type/aggregate_id/event_type`), and records an idempotent delivery receipt in `platform.event_trigger_deliveries`:

```sql
INSERT INTO platform.event_trigger_deliveries (...)
VALUES (...)
ON CONFLICT (trigger_name, event_id) DO UPDATE SET payload = EXCLUDED.payload
RETURNING id;
```

`migrations/000009_hasura_bridge.up.sql` creates `platform.event_trigger_deliveries` with `UNIQUE(trigger_name, event_id)`, indexes on `(event_id, received_at)` and `(aggregate_type, aggregate_id)`, an operation `CHECK`, and revokes `INSERT/UPDATE/DELETE/TRUNCATE` from `PUBLIC`. The down migration drops the table. The receipt table is the hand-off point for downstream event consumers if they want to replay/observe outbox deliveries; it does not replace Kafka or the existing outbox relay.

Note on metadata format v3: event triggers are stored **inside the watched table's metadata file** (`platform_outbox_events.yaml` under `event_triggers:`), not in a root `event_triggers.yaml`. This was confirmed against Hasura v2.51.11 and is what the generator emits.

---

## 6. Configuration and Secrets

Environment variables (see `.env.example`; Compose also requires real values in `.env`):

| Variable | Default / requirement |
| :--- | :--- |
| `HASURA_ENABLED` | `false` in the API when unset; `.env.example` and Compose set `true` for the local Hasura profile. When enabled, both webhook secrets are mandatory. |
| `HASURA_ACTION_SECRET` | >= 32 bytes. Shared with Hasura Action `headers` (`value_from_env`). |
| `HASURA_EVENT_SECRET` | >= 32 bytes, must differ from the Action secret. Shared with the Event Trigger header (`value_from_env`). |
| `HASURA_ADMIN_SECRET` | Hasura admin secret for metadata apply/console/export only; never given to clients. |
| `HASURA_VERSION` | `v2.51.11` |
| `HASURA_PORT` | Host loopback port for local GraphQL, default `18081` (binds `127.0.0.1` only). |
| `HASURA_GRAPHQL_DATABASE_URL` | PostgreSQL URL used by Hasura (same application database in Compose/K8s blueprint). |
| `HASURA_GRAPHQL_METADATA_DATABASE_URL` | PostgreSQL URL for the Hasura catalog (`hdb_catalog`); same DB in this blueprint. |
| `HASURA_API_BASE_URL` | Base URL Hasura uses to reach the Go API when applying metadata (`http://api:8080` in Compose, `http://<release>-api:<port>` in Helm/K8s). |

Production validation in `internal/platform/config` rejects `HASURA_ACTION_SECRET` / `HASURA_EVENT_SECRET` shorter than 32 bytes, values prefixed `development-only-`, and identical Action/Event secrets. Rotate the secrets through the operator's secret manager (`ExternalSecret` keys `HASURA_ACTION_SECRET`, `HASURA_EVENT_SECRET`, `HASURA_GRAPHQL_ADMIN_SECRET`, `HASURA_GRAPHQL_DATABASE_URL`, `HASURA_GRAPHQL_METADATA_DATABASE_URL` from Vault path `nusantara/prod/hasura`) and re-apply metadata/restart as needed.

Production hardening recommendations (not yet executed as part of the local delivery):
- Create a dedicated PostgreSQL role for Hasura instead of reusing the application owner role: `SELECT` on the 58 tracked tables, plus DDL/DML on `hdb_catalog` as required by Hasura metadata/event storage. The application role remains the only role allowed to write business tables.
- `HASURA_GRAPHQL_ENABLE_CONSOLE=false` and `HASURA_GRAPHQL_DEV_MODE=false` are already set for the delivered Compose/K8s/Helm manifests. The admin secret must never be exposed to the browser.
- Expose GraphQL only through the WAF ingress with rate limiting and an allow-list of operations/queries if required; `/internal/hasura/*` on the Go API must remain cluster-internal.
- Webhook auth calls the Go API synchronously on every GraphQL request; size Hasura and API replicas/HPA and monitor auth-hook latency and 401 rates.

---

## 7. Local Run and Verification

```sh
cp .env.example .env   # or reuse an existing .env; add/rotate HASURA_* keys
# .env.example secrets are development-only and rejected by production validation.

docker compose --profile hasura up -d --build --wait
docker compose --profile hasura ps -a
# hasura: healthy (http://127.0.0.1:18081/healthz)
# hasura-metadata: exits 0 after metadata apply + reload
# api: healthy, logs "hasura GraphQL bridge enabled"

# Run the automated end-to-end smoke test against the live stack
node deploy/hasura/smoke-test.mjs
```

The apply job (`deploy/hasura/Dockerfile` + `apply.sh`) copies the read-only `/hasura-project` to `/tmp/hasura-project`, renders `__HASURA_API_BASE_URL__` with `HASURA_API_BASE_URL`, and runs `hasura-cli metadata apply` with bounded retries, followed by `hasura-cli metadata reload`. The expected log line is `Metadata is consistent`. To check manually:

```sh
docker compose --profile hasura run --rm --no-deps --entrypoint /bin/hasura-cli \
  hasura-metadata metadata ic list --project /hasura-project --skip-update-check

curl -s http://127.0.0.1:18081/healthz
# Anonymous login/register:
curl -s http://127.0.0.1:18081/v1/graphql -H 'content-type: application/json' \
  -d '{"query":"mutation { login(input:{email:\"user@example.com\",password:\"<password>\"}) { accessToken sessionId } }"}'
```

### Verification evidence (2027-01-01, local workstation)

| Check | Command | Result |
| :--- | :--- | :--- |
| Go format/vet/race suite | `go vet ./cmd/... ./internal/...` + `go test -p 1 -race -count=1 ./cmd/... ./internal/...` in `golang:1.27.5-bookworm` with PostgreSQL 16 + Redis 7 | PASS: all packages `ok`, including `internal/hasura` and the new `TestIntegrationHasuraBridge`; 0 races |
| Metadata generation | `node deploy/hasura/generate.mjs --check` | 69 files up to date: 58 tables, 403 SELECT permissions, 12 actions, 1 event trigger |
| Live Hasura startup | `docker compose --profile hasura up -d --build --wait` | `hasura` healthy on `127.0.0.1:18081`; `hasura-metadata` exited 0; `metadata ic list` has no inconsistent objects ("Metadata is consistent") |
| Live GraphQL/action/event smoke | `node deploy/hasura/smoke-test.mjs` | **29/29 checks passed**: health, anonymous role denied table reads, register/login Actions, invalid token rejection, customer A/B row isolation for profiles and accounts, column/table permission denials, `X-Hasura-Role` role switching and denial, createTransfer reaches Go domain rules, Action error code forwarding, Event Trigger delivery + idempotent receipt, webhook secret separation |
| K8s manifests | `kubeconform -strict -ignore-missing-schemas deploy/k8s/base` (Docker `ghcr.io/yannh/kubeconform:v0.6.7`) | **28 resources / 10 files: 21 valid, 0 invalid, 0 errors, 7 skipped** (operator CRDs without built-in schemas); includes Hasura ConfigMap/Deployment/Service/Job and NetworkPolicies |
| Helm chart | `helm lint` + `helm template` (`alpine/helm:3.16.3`), rendered output validated with kubeconform v0.6.7 | 1 chart linted, 0 failed; **11 rendered resources, 11 valid, 0 invalid, 0 errors, 0 skipped** (Hasura ConfigMap/Deployment/Service/PDB + metadata Job alongside API/relay) |

The smoke test cleans up its synthetic accounts/profiles/sessions/outbox rows. Test users created through `register` are intentionally left in place because `audit.events` is append-only and references the actor; every run uses fresh random emails.

---

## 8. Kubernetes and Helm

- **Kustomize base** (`deploy/k8s/base`):
  - `hasura.yaml`: `ConfigMap` (`nusantara-hasura-config` with auth hook URL, console/dev/telemetry disabled), `Deployment` (`nusantara-hasura`, 2 replicas, rolling update, `/healthz` probes, topology spread, no service account token, read-only Capabilities drop), `Service` (`nusantara-hasura:8080`, ClusterIP), and one-shot `Job` (`nusantara-hasura-metadata-apply`) using the metadata image built from `deploy/hasura/Dockerfile`.
  - `external-secrets.yaml`: `ExternalSecret nusantara-hasura-secrets` and additional `HASURA_ACTION_SECRET` / `HASURA_EVENT_SECRET` entries on the API secret. Adjust Vault paths/properties to the operator's secret manager.
  - `network-policies.yaml`: `nusantara-api-policy` allows ingress from Hasura pods (auth hook/Actions/Events); `postgres-ha-policy` allows Hasura egress/ingress to PostgreSQL; new `nusantara-hasura-policy` allows ingress only from WAF/observability namespaces and egress only to PostgreSQL, the API (port 8080), and cluster DNS.
  - `deployment-api.yaml`: adds `HASURA_ENABLED=true`; `kustomization.yaml` includes `hasura.yaml`.
- **Helm** (`deploy/helm/nusantara-finance`): `hasura.*` values (image, replicas, port, secret name, env, resources, PDB, metadata job image/backoff). Templates: `templates/hasura.yaml` (ConfigMap, Deployment, Service, PDB) and `templates/hasura-metadata-job.yaml` (post-install/post-upgrade hook Job with `helm.sh/hook-delete-policy: before-hook-creation`). `values.yaml` also adds `HASURA_ENABLED=true` to the API env.
- **Images**: build and push `ghcr.io/nusantara-finance/hasura-metadata:<tag>` from `deploy/hasura` (the supplied `values`/`k8s` manifests use `:latest`/tag `0.11.0` placeholders and the operator must publish the image to their registry). Hasura engine image is the upstream `hasura/graphql-engine:v2.51.11`.
- The Job must run after the database migrations (migration 000009 must exist) and after the Hasura Deployment is healthy. In Helm the post-install hook Job runs after resources are created; in Kustomize run the Job after applying the base (or re-run it after metadata changes). The apply script retries for up to ~45 seconds for Hasura readiness.

### Operational notes

- Hasura stores its catalog in the same PostgreSQL database (`hdb_catalog` schema). Backups/PITR that cover the database cover Hasura metadata too; metadata is also reproducible from `deploy/hasura/project`.
- Metadata apply is additive/idempotent for the tracked set; after changing the generator, re-run the metadata job and verify `metadata ic list` is empty.
- Hasura does not cache authorization decisions for table reads beyond its schema cache; role/tenant changes in `identity.user_roles` take effect on the next GraphQL request through the auth hook.
- Horizontal scaling: Hasura instances are stateless; the metadata apply job should run once per deployment, not per replica.

---

## 9. Migrating Hasura Metadata V2 to V3

This project uses **Hasura GraphQL Engine v2.51.11** with **CLI project/metadata format v3**, not Hasura DDN (the Hasura v3 product). The "V2 -> V3" migration below is about the metadata project format used by the Hasura v2 CLI and engine. Existing V2-format projects can be upgraded as follows:

1. **Pin the engine/CLI versions together.** Use `hasura/graphql-engine:v2.51.11` and CLI `hasura/graphql-engine:v2.51.11.cli-migrations-v3` (or `hasura-cli` v2.51.11). Do not mix an old CLI v2 project layout with the v3 image.
2. **Back up the live metadata** before touching it:
   ```sh
   hasura metadata export --endpoint "$HASURA_GRAPHQL_ENDPOINT" \
     --admin-secret "$HASURA_GRAPHQL_ADMIN_SECRET" -o json > metadata-v2-backup.json
   ```
3. **Start a v3 CLI project and apply the legacy metadata.** A v2 project has `metadata/tables.yaml`, `metadata/actions.yaml`, `metadata/event_triggers.yaml`, `metadata/functions.yaml`, etc. With a v3 CLI run `hasura init --version 3` in a new directory and point `HASURA_GRAPHQL_ENDPOINT` / admin secret at a staging copy of the database. Then apply the old metadata to the v3 engine (the engine accepts legacy-style metadata over the API), and **export** it again from the v3 CLI:
   ```sh
   hasura metadata apply  --endpoint "$ENDPOINT" --admin-secret "$ADMIN" --project legacy-v2-project
   hasura metadata export --endpoint "$ENDPOINT" --admin-secret "$ADMIN" --project new-v3-project
   ```
   The exported v3 tree is the conversion: source-scoped `databases/databases.yaml`, `databases/default/tables/tables.yaml` + per-table files, and `version.yaml: version: 3`. Review the diff; do not carry over stale inconsistent objects.
4. **Understand the layout changes** (the generator already emits the target shape):

   | V2 project layout | V3 metadata format |
   | :--- | :--- |
   | `metadata/tables.yaml` (flat list including schema/table sources) | `metadata/databases/databases.yaml` with `sources` (`name`, `kind: postgres`, `configuration.connection_info`, `tables: "!include default/tables/tables.yaml"`) |
   | `metadata/tables/<schema>_<table>.yaml` | `metadata/databases/<source>/tables/<schema>_<table>.yaml` |
   | `metadata/event_triggers.yaml` (root) | `event_triggers:` list inside the watched table's metadata file (`databases/<source>/tables/<schema>_<table>.yaml`) |
   | `metadata/functions.yaml`, `metadata/remote_schemas.yaml` | source-scoped where applicable; root files for actions/cron/allow-list/query collections remain (empty placeholders in this repo) |
   | `config.yaml` with `version: 2` and `metadata_directory` | `config.yaml` with `version: 3`, `metadata_directory: metadata`, `actions.kind: synchronous`, `handler_webhook_baseurl` |
   | Database URL embedded in `tables.yaml`/`databases.yaml` | `databases.yaml` references `from_env: HASURA_GRAPHQL_DATABASE_URL` (secret never on disk) |

5. **Re-check behavioral differences that affect permissions:**
   - `admin` is reserved; use `platform_admin` (or another non-reserved role name) in permissions and in the auth hook's session variables. Check every `select_permissions`/action permission for `role: admin` and rename consistently.
   - Webhook-auth responses must be a flat `map<text,text>` with `x-hasura-role`; `x-hasura-allowed-roles` cannot be an array in the response. The auth hook must validate a requested `X-Hasura-Role` against roles the user holds before returning it. (The Go hook in `internal/hasura/auth.go` does this.)
   - Validate Action handler payload shape against your Hasura version (the Go handler accepts both flat argument maps and the single `input`-wrapped shape).
   - Event Trigger metadata location moved into the table entry; a root `event_triggers.yaml` is ignored by v3 apply, resulting in no triggers being created. Verify with `metadata export` or by observing `hdb_catalog` receipts.
6. **Validate and cut over** in staging: run `hasura metadata ic list` (must be empty), exercise anonymous Actions, authenticated GraphQL row filters, role switching, Event Trigger delivery (insert an outbox row and read `platform.event_trigger_deliveries`), then apply the same v3 project to production during a change window. Keep `metadata-v2-backup.json` for rollback; rollback to the old layout requires matching the old CLI/engine image, so a blue/green or staging rehearsal is recommended.
7. **Do not migrate to Hasura DDN / GraphQL Engine v3 product** for this layer. This delivery intentionally stays on self-hosted Hasura v2.51.11 with metadata format v3 so Actions, Event Triggers, webhook auth, and the local/K8s deployment model remain supported without re-architecture.

Common pitfalls:

- Missing `HASURA_GRAPHQL_METADATA_DATABASE_URL` makes Hasura use `HASURA_GRAPHQL_DATABASE_URL`; both are set in the delivered manifests. If they point at different databases, Event Triggers and table metadata can end up split.
- Applying metadata before migration 000009 fails on the missing `platform.event_trigger_deliveries` table; migration job must succeed first.
- `HASURA_GRAPHQL_UNAUTHORIZED_ROLE` together with `HASURA_GRAPHQL_AUTH_HOOK` is a fatal startup error in v2.51.11 (the hook must return the anonymous session itself).
- Metadata drift: always change `generate.mjs`, regenerate, and let CI `--check` catch uncommitted metadata edits.

---

## 10. Scope Boundaries and External Gates

Delivered and locally verified: Go webhook bridge + unit/integration/race tests, migration 000009, generated metadata (permissions/relationships/actions/event trigger), Compose profile + metadata apply job, Kubernetes/Helm manifests and network policies, smoke test, CI metadata validation, and this documentation.

Not claimed as done (external/operator gates):

- Live multi-AZ Kubernetes deployment, image publishing to `ghcr.io`, Vault/ExternalSecret population, WAF ingress routing for GraphQL, and production secret rotation.
- Dedicated least-privilege PostgreSQL role for Hasura and tenant-scoped row filters for staff roles; these are hardening follow-ups noted above.
- 24-hour soak, multi-GB PITR drill, external penetration test/DAST, partner/core-banking/gateway production integrations, formal UAT, and BI/OJK/PPATK approvals (the pre-existing `P11-09d` external gate).
