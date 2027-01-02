# Observability

This document describes the observability actually implemented in the Go
services and the self-hosted stack that collects the data. It separates what is
implemented and locally verified from what remains an operational/external
gate (see [Boundaries and external gates](#boundaries-and-external-gates)).

## 1. What is implemented

| Area | Implementation | Location |
| :--- | :--- | :--- |
| Metrics registry | Isolated Prometheus registry per API process (no global state): Go runtime, process, HTTP RED, gRPC, ledger posting latency, build info, scrape-time business gauges | `internal/platform/metrics/` |
| HTTP middleware | `http_requests_total{service,method,route,status}`, `http_request_duration_seconds{service,method,route}`, `http_requests_in_flight`; `route` is the matched Gin template (bounded cardinality), unmatched requests are `route="unmatched"`; `/metrics` scrapes are not counted | `internal/platform/metrics/http.go` |
| Metrics endpoint | `GET $METRICS_PATH` (default `/metrics`) on the main HTTP port (8080) so the existing Kubernetes scrape annotation works | `internal/app/router.go` |
| Tracing | OpenTelemetry SDK, OTLP/gRPC exporter, `BatchSpanProcessor` (2s), `ParentBased(TraceIDRatioBased)` sampler, W3C `traceparent`/`baggage` propagator. Export is enabled only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set; otherwise the no-op provider is used and nothing is exported | `internal/platform/telemetry/telemetry.go` |
| HTTP spans | Server span `<METHOD> <route>` with `http.request.method`, `http.route`, `url.path`, `server.address`, `client.address`, `http.response.status_code`, `http.response.body.size`; 5xx marks the span as error; inbound `traceparent` is continued | `internal/platform/telemetry/http.go` |
| PostgreSQL spans | pgx `QueryTracer` on the pool: client span `<VERB> <database>` (SQL text is never attached). Only queries with a parent span are traced so pool health checks do not create orphan roots | `internal/platform/telemetry/pgx.go` |
| Redis spans | go-redis hook: `redis.<command>` and `redis.pipeline` client spans | `internal/platform/telemetry/redis.go` |
| Kafka spans | `PRODUCER` span `publish <topic>` in the outbox relay sink; W3C `traceparent` is injected into the Kafka record headers | `internal/platform/telemetry/grpc.go`, `internal/eventing/kafka.go` |
| Log correlation | zerolog JSON access logs include `trace_id` and `span_id` when a span context exists (gRPC logs too) | `internal/platform/middleware/request_logger.go`, `internal/platform/telemetry/grpc.go` |
| gRPC server (opt-in) | Real `google.golang.org/grpc` server with standard Health (`grpc.health.v1.Health`) and server reflection, structured access logs, panic recovery, tracing and `grpc_server_started_total` / `grpc_server_handled_total` / `grpc_server_handling_seconds` interceptors. There are no business RPC services yet | `internal/platform/grpcsrv/`, `internal/platform/metrics/grpc.go` |
| pprof (opt-in) | Dedicated admin listener exposing `/debug/pprof/*`; production validation forces loopback binding when enabled | `internal/platform/server/pprof.go` |
| Business metrics | `financial.Service.PostJournal`, `txengine` posting/reversal observe `financial_ledger_post_duration_seconds{status}`; scrape-time gauges for outbox backlog, unbalanced journals and PostgreSQL pool | `internal/financial/ledger.go`, `internal/txengine/`, `internal/app/observability.go` |
| Local stack | Compose profile `observability`: OTel Collector, Tempo, Loki, Prometheus (with alert rules), Grafana (provisioned datasources + dashboard) | `docker-compose.yml`, `deploy/observability/` |
| Kubernetes / Helm | In-namespace observability manifests, ConfigMap generation, NetworkPolicy, corrected OTLP endpoint, gRPC port, synced config assets | `deploy/k8s/base/observability.yaml`, `deploy/helm/nusantara-finance/templates/observability.yaml` |
| Load / profiling | k6 load/soak script, Go benchmarks for the HTTP metrics and tracing middleware, live `/debug/pprof` endpoint | `deploy/scripts/load-test.js`, `internal/platform/metrics/bench_test.go`, `internal/platform/telemetry/bench_test.go` |

## 2. Metric contract

All names below are emitted by `cmd/api` (label `service` = `APP_NAME`, default
`nusantara-finance-api`). They are the contract used by
`deploy/observability/prometheus/alerts.yaml` and the Grafana dashboard; change
all three together.

| Metric | Type | Labels | Source |
| :--- | :--- | :--- | :--- |
| `http_requests_total` | counter | `service, method, route, status` | HTTP middleware |
| `http_request_duration_seconds` | histogram | `service, method, route` | HTTP middleware |
| `http_requests_in_flight` | gauge | – | HTTP middleware |
| `grpc_server_started_total` | counter | `grpc_service, grpc_method, grpc_type` | gRPC interceptor |
| `grpc_server_handled_total` | counter | `grpc_service, grpc_method, grpc_type, grpc_code` | gRPC interceptor |
| `grpc_server_handling_seconds` | histogram | `grpc_service, grpc_method, grpc_type` | gRPC interceptor |
| `financial_ledger_post_duration_seconds` | histogram | `status` (`ok`/`error`) | `financial.Service.PostJournal`, `txengine` posting + reversal |
| `nusantara_outbox_pending_events` | gauge (scrape-time query) | – | `platform.outbox_events` (`status='PENDING'`) |
| `nusantara_outbox_failed_events` | gauge (scrape-time query) | – | `platform.outbox_events` (`status='FAILED'`) |
| `nusantara_ledger_unbalanced_journals_total` | gauge (scrape-time query) | – | journals where `SUM(DEBIT) <> SUM(CREDIT)`; must stay `0` |
| `nusantara_db_pool_acquired_connections`, `_idle_connections`, `_total_connections`, `_max_connections` | gauge | – | `pgxpool.Stat()` |
| `nusantara_build_info` | gauge | `service, version` | build metadata |
| `go_*`, `process_*` | various | – | Prometheus Go/process collectors |

Scrape-time gauges run with a 3s timeout (per scrape); if the query fails the
gauge is exported as `NaN` rather than a stale or fake value.

The outbox relay (`cmd/outbox-relay`) does not expose its own `/metrics`
endpoint; its Kafka publish activity is observable through traces and through
the outbox gauges above.

## 3. Trace shape

```
HTTP request (SERVER span "POST /api/v1/transfers")
├── pgx CLIENT span "SELECT nusantara_finance"   (one per statement, verb only)
├── redis CLIENT span "redis.get" / "redis.eval" (rate limiter, cache)
└── ... response attributes + status

outbox-relay: PRODUCER span "publish nusantara.outbox.v1"
   └── traceparent header on the Kafka record (consumer can continue the trace)
```

Inbound HTTP `traceparent` and gRPC metadata `traceparent` are honoured. The
structured access log line for the request carries the same `trace_id`.

## 4. Configuration

| Variable | Default | Notes |
| :--- | :--- | :--- |
| `METRICS_ENABLED` | `true` | Serves `/metrics` and registers HTTP metrics middleware |
| `METRICS_PATH` | `/metrics` | Must be an absolute path without whitespace/query |
| `PPROF_ENABLED` | `false` | Starts the dedicated admin listener when `true` |
| `PPROF_HOST` | `127.0.0.1` | In `APP_ENV=production` must be a loopback address |
| `PPROF_PORT` | `6060` | Must differ from `HTTP_PORT` and `GRPC_PORT`; Compose publishes it on `127.0.0.1` only |
| `GRPC_ENABLED` | `false` | Starts the gRPC health/reflection listener when `true` |
| `GRPC_HOST` | `0.0.0.0` | |
| `GRPC_PORT` | `9090` | Must differ from `HTTP_PORT` and `PPROF_PORT` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | empty | Absolute `http(s)://host[:port]` URL. Empty = tracing disabled. No port = `:4317` (`:443` for https). `http://` uses insecure gRPC; `https://` uses TLS |
| `OTEL_SERVICE_NAME` | `APP_NAME` (`nusantara-finance-api`) | `service.name` resource attribute |
| `OTEL_TRACES_SAMPLER_RATIO` | `1.0` | `0`–`1`, head-based ratio sampler |

K8s base sets the API to `OTEL_TRACES_SAMPLER_RATIO=0.2`, gRPC enabled, pprof
disabled. Compose enables gRPC and pprof for local verification and leaves the
OTLP endpoint empty in `.env.example`.

## 5. Local stack (Docker Compose)

```powershell
# Start everything including the observability profile with trace export on.
$env:OTEL_EXPORTER_OTLP_ENDPOINT = "http://otel-collector:4317"
docker compose --profile observability up -d --build --wait
```

| Service | Host URL (loopback) | Purpose |
| :--- | :--- | :--- |
| Grafana | http://127.0.0.1:13000 | UI, credentials from `.env` (`GRAFANA_ADMIN_USER`/`GRAFANA_ADMIN_PASSWORD`, no default password) |
| Prometheus | http://127.0.0.1:19090 | targets + `alerts` rule group |
| Tempo | http://127.0.0.1:13200 | trace search API/UI |
| Loki | http://127.0.0.1:13100 | log store, OTLP HTTP ingest at `/otlp` |
| OTel Collector | 14317 (gRPC), 14318 (HTTP), 18889 (Prometheus exporter) | OTLP fan-out: traces → Tempo, metrics → Prometheus, logs → Loki |
| API `/metrics` | http://127.0.0.1:18080/metrics | Prometheus exposition |
| API gRPC | 127.0.0.1:19091 | `grpc.health.v1.Health/Check`, reflection |
| API pprof | http://127.0.0.1:16060/debug/pprof/ | CPU/heap/goroutine profiles |

`OTEL_EXPORTER_OTLP_ENDPOINT` is read by both `api` and `outbox-relay` in
Compose. If it is left empty while the observability profile runs, metrics and
Grafana still work but Tempo receives no traces.

Collector pipeline (`deploy/observability/otel/otel-collector-config.yaml`):
OTLP gRPC/HTTP receivers → `memory_limiter` → `batch` → Prometheus exporter
(:8889), OTLP/gRPC to `tempo:4317`, OTLP/HTTP to `http://loki:3100/otlp`.

### Verification commands and measured results

All commands below were executed against the local Compose stack on
`2027-01-01/02` (see `docs/PHASE12_DELIVERY.md` for the summary):

```powershell
# 1. Metrics are real (non-empty, labelled, business gauges present)
curl.exe -s http://127.0.0.1:18080/metrics | Select-String "http_requests_total|nusantara_ledger_unbalanced|financial_ledger_post_duration"

# 2. Prometheus targets up and rules loaded
curl.exe -s http://127.0.0.1:19090/api/v1/targets
curl.exe -s http://127.0.0.1:19090/api/v1/rules

# 3. k6 load test (runs on the Compose network; 25 read req/s + 1 invalid login/s)
docker run --rm --network nusantara-finance_default `
  -v "${PWD}/deploy/scripts:/scripts:ro" -e BASE_URL=http://api:8080 `
  grafana/k6 run /scripts/load-test.js

# 4. Traces reached Tempo (run after the load test + ~2s batch flush)
curl.exe -s "http://127.0.0.1:13200/api/search?tags=service.name%3Dnusantara-finance-api&limit=5"

# 5. Grafana provisioning
#    /api/health -> ok; /api/datasources -> Prometheus, Tempo, Loki;
#    /api/search?type=dash-db -> "Nusantara Finance — Financial Core & SLO Overview"

# 6. pprof admin listener
curl.exe -s -o NUL -w "%{http_code}" http://127.0.0.1:16060/debug/pprof/

# 7. Benchmarks
go test -run XXX -bench . -benchmem ./internal/platform/metrics/... ./internal/platform/telemetry/...
```

Recorded results:

- **Prometheus**: targets `nusantara-api`, `otel-collector`,
  `otel-collector-internal`, `prometheus` all `up`; rule group
  `nusantara-finance-slo-alerts` loaded with **13 rules**.
- **k6** (`RATE=25`, `DURATION=30s`, `LOGIN_RATE=1`): 2 310 checks, **100 %
  succeeded**, `http_req_failed = 0.00 %`, `http_req_duration` p95 ≈ 3.2 ms,
  p99 ≈ 5.4 ms (login probe max ≈ 0.35 s; it is intentionally expensive and
  separately budgeted via `login_latency`). `/api/v1` returns `429` once the
  per-client rate limit (120 req/min) is exceeded; the script treats that as
  the expected protection response. A 25 s first run without the separate
  login budget failed the threshold (p99 5 s) — the script was corrected, not
  the thresholds.
- **Tempo**: search returns traces for `service.name=nusantara-finance-api`
  whose root span is `GET /health/live` (`SPAN_KIND_SERVER`) with HTTP
  attributes; child pgx/Redis spans appear for traced requests. Before the
  pgx tracer was restricted to parented queries, pool health-check queries
  appeared as standalone `SELECT` root traces; that noise was removed.
- **Grafana**: `/api/health` → `ok`; datasources Prometheus (default), Tempo,
  Loki; one provisioned dashboard in the `Nusantara Finance` folder.
- **pprof**: `GET /debug/pprof/` returns `200` on the dedicated admin port;
  not routed on the public API listener.
- **Benchmarks** (AMD-ish 4-vCPU container, `-benchtime=200ms`):

  | Benchmark | ns/op | B/op | allocs/op |
  | :--- | ---: | ---: | ---: |
  | `BenchmarkHTTPMiddleware` | ~962 | 211 | 5 |
  | `BenchmarkMetricsScrape` (fake providers) | ~923 000 | 190 061 | 1 174 |
  | `BenchmarkHTTPTracingNoop` | ~2 765 | 1 360 | 17 |
  | `BenchmarkHTTPTracingRecording` | ~6 467 | 3 585 | 22 |

  The no-op tracing numbers include Gin's own test routing; the incremental
  cost of a recorded span is roughly 3.7 µs/request in this setup.

## 6. Alerts and dashboard

`deploy/observability/prometheus/alerts.yaml` (13 rules, evaluated by
Prometheus; **no Alertmanager is included**, so alerts are visible in the
Prometheus UI/API as firing but are not routed to email/Slack/PagerDuty):

Application (fire from the Go metrics above): `NusantaraAPITargetDown`,
`HighAPIErrorRate`, `HighAPILatencyP99`, `HighGRPCErrorRate`,
`LedgerPostingLatencyBreach`, `LedgerPostingErrors`, `LedgerInvariantViolation`,
`OutboxQueueLagHigh`, `OutboxFailedEvents`.

Infrastructure (fire only when the operator scrapes CloudNativePG / Strimzi /
redis_exporter metrics in the target cluster; absent from the local Compose
stack): `PostgresReplicationLagHigh`, `PostgresWALArchivingFailing`,
`KafkaUnderReplicatedPartitions`, `RedisInstanceDown`.

Dashboard `deploy/observability/grafana/dashboard-financial-core.json` (UID
`nusantara-financial-core-slo`, 9 panels): API availability, outbox pending
lag, ledger invariant breaks, API latency p50/p95/p99, ledger posting latency
p50/p95/p99, HTTP request rate by route/status, PostgreSQL pool connections,
gRPC handled RPCs by code, outbox pending/failed.

## 7. Kubernetes and Helm

- `deploy/k8s/base/observability.yaml` deploys `otel-collector`, `tempo`,
  `loki`, `prometheus`, `grafana` into the application namespace with fixed
  Service names. Config files are generated from
  `deploy/k8s/base/observability/` via `configMapGenerator`.
- Assets are synced from `deploy/observability/`:
  `node deploy/scripts/sync-observability.mjs` (`--check` in CI). Never edit the
  copies under `deploy/k8s/base/observability/` or
  `deploy/helm/nusantara-finance/files/observability/` by hand.
- `deployment-api.yaml` now points `OTEL_EXPORTER_OTLP_ENDPOINT` at
  `http://otel-collector:4317` (same namespace; previously it pointed at an
  `observability` namespace that did not exist in the manifests), exposes gRPC
  port 9090, and the API pod labels include `app.kubernetes.io/name` so the
  pre-existing NetworkPolicies actually select it.
- NetworkPolicies: API/relay → collector `4317`; Prometheus → API `8080` and
  collector `8889/8888`; collector → Tempo `4317`/Loki `3100`; Grafana →
  Prometheus/Tempo/Loki. The previous `observability`-namespace rules are
  retained so an operator can move the stack into that namespace unchanged.
- Helm `observability.enabled` (default `true`) renders the same stack with
  release-scoped API scrape target. Service names are fixed (not
  release-prefixed) because the synced configs address `tempo:4317`,
  `loki:3100`, etc. The Grafana admin password is read from the
  operator-managed Secret `observability.grafanaAdminSecret` (key `password`,
  default `nusantara-grafana-admin`); no credential is committed.
- Storage in K8s is `emptyDir` (single replica, dev/staging validation). For
  production attach PersistentVolumeClaims or switch the API env to managed
  Tempo/Loki/Prometheus endpoints and set `observability.enabled=false`.

## 8. Boundaries and external gates

Not implemented or not claimed:

- **No Alertmanager / notification routing.** Rules are evaluated and visible,
  but paging/email delivery requires deploying Alertmanager (or Grafana Alerting)
  with the operator's contact points.
- **No stdout log shipping in the local stack.** The API and relay write
  structured zerolog JSON to stdout, correlated with traces via `trace_id`.
  The collector's OTLP logs pipeline to Loki is configured, but no service
  currently exports OTLP logs and Promtail/Alloy is not included, so the local
  Loki has no application logs. In Kubernetes, pod stdout is collected by the
  cluster's logging layer.
- **Loki is provisioned but effectively idle** locally until an OTLP log
  emitter or log shipper is added.
- **No business gRPC services.** The gRPC listener exposes Health and
  reflection only; financial APIs remain REST/JSON.
- **No continuous profiler.** pprof is on-demand and disabled in the K8s base;
  no Pyroscope/Parca agent or Grafana profiling datasource is configured.
- **No 24-hour soak or multi-AZ/live-cluster validation** was run. The k6
  script supports long `DURATION` values for a staging soak, and the Prometheus
  rules include infrastructure metrics that only exist once the operator's
  database/Kafka/Redis exporters are scraped.
- **External/regulatory gates** (BI/OJK/PPATK approvals, partner contracts,
  external penetration test, formal UAT) are tracked in `TASKS.md` and remain
  open; nothing in this observability work changes them.
