# Deployment

## 1. Current delivery status

| Environment | Status |
|---|---|
| Local development | Implemented with Docker Compose: PostgreSQL 16, Redis 7, migration job, API |
| CI image build | Implemented in GitHub Actions |
| Staging | **Not created**; configuration contract below |
| Production | **Not created and not authorized for real-money use**; Kubernetes/Helm, backups, secrets, and edge controls are release gates |

Phase 1 deliberately does not ship unverified Kubernetes/Helm manifests. The deployment contract below defines what those manifests must satisfy when the target cluster and environment are known.

## 2. Local Docker Compose

```sh
cp .env.example .env
# edit .env; replace all local passwords
docker compose up -d --build --wait
curl http://127.0.0.1:18080/health/live
curl http://127.0.0.1:18080/health/ready
```

Services:

| Service | Image | Exposure | Notes |
|---|---|---|---|
| `postgres` | `postgres:16-alpine` | `127.0.0.1:${POSTGRES_PORT:-55432}` only | Persistent volume, healthcheck, init script creates `nusantara_finance_test` |
| `redis` | `redis:7-alpine` | `127.0.0.1:${REDIS_PORT:-56379}` only | Password required, append-only persistence, healthcheck |
| `migrate` | Built API image with `/app/migrate` entrypoint | None | Runs `up`, exits, must complete successfully before API starts |
| `api` | Built API image `/app/api` | `127.0.0.1:${API_PORT:-18080}` only | Non-root UID 10001, read-only root FS, `/tmp` tmpfs, all capabilities dropped, readiness healthcheck |

Redis is started with `--requirepass`, which is visible to `docker inspect` in this local-only setup. Do not treat Compose secrets or command arguments as a production secret-management pattern. In production, use a managed Redis service or protected secret injection.

Compose reads `.env` for interpolation and injects container service names (`postgres`, `redis`, ports `5432`, `6379`) while blanking host-oriented `DATABASE_URL` and `REDIS_URL`.

If a machine's Docker provider does not relay published ports to the host, verify readiness from inside the API container:

```sh
docker compose exec -T api wget -qO- http://127.0.0.1:8080/health/ready
```

## 3. Image contract

The Dockerfile:

- Builds static Linux binaries `api` and `migrate` with `CGO_ENABLED=0` in `golang:1.27.5-alpine`.
- Uses `alpine:3.23` runtime with CA certificates and timezone data only.
- Runs as UID/GID `10001`; no shell login user is needed.
- Injects `VERSION`, `COMMIT`, `BUILD_TIME` through `-ldflags -X`.
- Declares a healthcheck on `/health/live`.
- Has no package manager installs, source code, compiler, credentials, or `.env` in the runtime stage.

Recommended build:

```sh
docker build \
  --build-arg VERSION="$(git describe --tags --always)" \
  --build-arg COMMIT="$(git rev-parse HEAD)" \
  --build-arg BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -t registry.example/nusantara-finance/api:VERSION .
```

CI publishes nothing. Pushing to a registry requires an approved release workflow and registry credentials.

## 4. Production deployment contract

### Workloads

- **Migration job:** same immutable image, `entrypoint: /app/migrate`, argument `up`, runs once per release before new API pods become ready. Restart policy on failure; logs collected; alerts on failure. No production `down` in the automated pipeline.
- **API deployment:** stateless pods, at least two replicas across zones when cluster permits, rolling updates with surge/unavailable settings that keep capacity, PodDisruptionBudget, anti-affinity, graceful termination.
- **Service/Ingress:** TLS at a trusted ingress/load balancer; only the API port exposed; PostgreSQL and Redis reachable only on private networks/security groups.

### Probes

| Probe | Path | Expected |
|---|---|---|
| Startup | `/health/live` | Pod has begun serving; startup failure budget covers worst-case database/Redis connection under startup timeout |
| Readiness | `/health/ready` | Only pods with PostgreSQL and Redis reachable receive traffic |
| Liveness | `/health/live` | Restart only when the process/HTTP stack is unhealthy, not when dependencies are down |

### Configuration and secrets

- Non-secret config via ConfigMap/environment: `APP_NAME`, `APP_ENV=production`, `LOG_LEVEL`, HTTP timeouts, CORS origins, trusted proxy CIDRs, pool sizes, rate-limit settings.
- Secrets via Vault/managed secret service/External Secrets or cloud secret integration: `DATABASE_URL` (prefer TLS `sslmode=verify-full`) or discrete `DB_PASSWORD`, `REDIS_URL` with TLS/auth, future signing keys and provider credentials.
- Do not bake secrets into images, ConfigMaps, Helm values committed to Git, or command-line arguments.
- Set `DB_AUTO_MIGRATE=false` explicitly. Production config rejects `true`.
- `HTTP_TRUSTED_PROXIES` must contain only the actual ingress/load-balancer source ranges; never `0.0.0.0/0`.
- `HTTP_CORS_ALLOWED_ORIGINS` lists exact customer/admin/merchant web origins. No wildcard.

### Security context (reference)

```yaml
runAsNonRoot: true
runAsUser: 10001
runAsGroup: 10001
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: ["ALL"]
seccompProfile:
  type: RuntimeDefault
```

Use a read-only root filesystem with an `emptyDir` mounted at `/tmp` if needed. Set `terminationGracePeriodSeconds` greater than `HTTP_SHUTDOWN_TIMEOUT` (default 15s); recommended 25-30s so the pre-stop delay and drain fit.

### Network and data services

- PostgreSQL and Redis are never exposed to the public internet. Use private subnets, security groups/network policies, TLS, authentication, and least-privilege database users.
- Separate migration credentials from runtime credentials where the database supports it; runtime should not own or alter schemas.
- Redis persistence/HA and PostgreSQL backup/PITR are production prerequisites, not optional add-ons.
- Object storage for future KYC documents must be private, encrypted, and accessed through short-lived signed URLs.

## 5. Release and rollback procedure

1. Build immutable image tagged with version and commit digest; run CI and container scan (scanner integration is still a Phase 2+ gate).
2. Back up/verify database recovery point. Apply forward-compatible (expand) migration job and wait for success.
3. Roll out API pods. Readiness must pass before traffic shifts. Monitor 5xx rate, latency, readiness failures, and logs.
4. If the application is faulty, roll back the deployment to the previous image digest. Database migrations are not automatically reversed; use expand/contract so the previous app version remains compatible.
5. If a migration must be corrected, create a new forward migration unless an approved incident procedure explicitly invokes rollback. The CLI production guard (`-allow-production`) is an emergency control, not a routine release step.
6. After a safe period, remove old structures in a later contract migration.

## 6. Backups and disaster recovery

Before production approval:

- Automated encrypted PostgreSQL backups plus point-in-time recovery (WAL archiving) or equivalent managed capability.
- Defined RPO/RTO per data class, approved by business and compliance; no numeric target is invented in Phase 1.
- Restore drills at least on a schedule approved by operations; a backup that has never been restored is unverified.
- Redis is treated as reconstructible for rate limits/cache; any future durable Redis use requires its own backup/recovery decision.
- Runbooks for PostgreSQL loss, Redis outage, migration failure, secret rotation, API rollback, and region/zone failover.

## 7. Observability and operations (planned)

Phase 1 emits structured JSON logs to stdout/stderr and exposes health probes. Before production:

- Collect logs centrally (Loki or approved platform) with retention and access controls; never log tokens, bodies, or PII.
- Add Prometheus metrics (request duration/count, dependency health, pool saturation, limiter errors, migration status) and alert rules.
- Add OpenTelemetry traces with context propagation and sampling; correlate logs, metrics, traces via request IDs.
- Dashboards for API golden signals, PostgreSQL, Redis, and business operations.
- Alerts for readiness failure, 5xx/latency SLO burn, limiter fail-closed, migration job failure, backup failure, and reconciliation breaks.

## 8. Local cleanup

```sh
docker compose down       # keep local volumes
docker compose down -v    # delete local database/Redis volumes (destructive, local only)
```

Never run reset/volume deletion against staging or production.
