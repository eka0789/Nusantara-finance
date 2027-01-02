// k6 load / soak test for the Nusantara Finance API.
//
// It exercises the endpoints that are reachable without credentials so it can
// run against any environment (local Compose, staging) without seeding data:
//   read_mix     liveness, readiness and API info at RATE req/s
//   login_probe  invalid login + unauthenticated /me at LOGIN_RATE req/s
//
// 401 (bad credentials / missing token) and 429 (the API's per-client rate
// limit, default 120 req/min) are expected outcomes and never count as failed
// requests. Because the rate limiter is intentionally low, /api/v1 responses
// under load are expected to be 200 or 429; the health probes are unlimited.
// Password verification on /identity/login is deliberately expensive, so it
// runs at a low separate rate and has its own latency budget.
//
// Usage (Compose network, API listening on api:8080):
//   docker run --rm --network nusantara-finance_default \
//     -v "${PWD}/deploy/scripts:/scripts:ro" -e BASE_URL=http://api:8080 \
//     grafana/k6 run /scripts/load-test.js
//
// Knobs (environment variables):
//   BASE_URL    default http://api:8080
//   RATE        read_mix requests per second, default 25
//   DURATION    default 30s (use e.g. 2h for a soak run in staging)
//   LOGIN_RATE  invalid logins per second, default 1
//   VUS_MAX     default 50
//
// Thresholds encode the local verification budget, not the production SLO.
import http from "k6/http";
import { check, sleep } from "k6";
import { Trend } from "k6/metrics";

const BASE_URL = __ENV.BASE_URL || "http://api:8080";
const RATE = Number(__ENV.RATE || 25);
const DURATION = __ENV.DURATION || "30s";
const LOGIN_RATE = Number(__ENV.LOGIN_RATE || 1);
const VUS_MAX = Number(__ENV.VUS_MAX || 50);

// Per-scenario latency trends so the expensive login probe has its own budget
// (the overall http_req_duration includes it).
const readLatency = new Trend("read_latency", true);
const loginLatency = new Trend("login_latency", true);

// Business 4xx responses (bad credentials, missing bearer token, rate limit)
// are expected outcomes of this script and must not fail the run.
http.setResponseCallback(http.expectedStatuses(200, 401, 429));

const loginPayload = JSON.stringify({
  email: "loadtest@example.invalid",
  password: "not-a-real-password",
});

export const options = {
  scenarios: {
    read_mix: {
      executor: "constant-arrival-rate",
      exec: "readMix",
      rate: RATE,
      timeUnit: "1s",
      duration: DURATION,
      preAllocatedVUs: Math.min(20, VUS_MAX),
      maxVUs: VUS_MAX,
      gracefulStop: "10s",
    },
    login_probe: {
      executor: "constant-arrival-rate",
      exec: "loginProbe",
      startTime: "1s",
      rate: LOGIN_RATE,
      timeUnit: "1s",
      duration: DURATION,
      preAllocatedVUs: 2,
      maxVUs: 10,
      gracefulStop: "15s",
    },
  },
  thresholds: {
    http_req_failed: ["rate<0.01"],
    checks: ["rate>0.99"],
    // Health/read mix and the deliberately expensive login probe have
    // separate latency budgets.
    read_latency: ["p(95)<500", "p(99)<1500"],
    login_latency: ["p(95)<3000"],
  },
  summaryTrendStats: ["avg", "min", "med", "p(90)", "p(95)", "p(99)", "max"],
};

export function readMix() {
  const live = http.get(`${BASE_URL}/health/live`, { tags: { endpoint: "health_live" } });
  readLatency.add(live.timings.duration);
  check(live, { "live is 200": (r) => r.status === 200 });

  const ready = http.get(`${BASE_URL}/health/ready`, { tags: { endpoint: "health_ready" } });
  readLatency.add(ready.timings.duration);
  check(ready, { "ready is 200": (r) => r.status === 200 });

  const info = http.get(`${BASE_URL}/api/v1`, { tags: { endpoint: "api_info" } });
  readLatency.add(info.timings.duration);
  check(info, { "info is 200 or rate-limited": (r) => r.status === 200 || r.status === 429 });

  sleep(0.05);
}

export function loginProbe() {
  const login = http.post(`${BASE_URL}/api/v1/identity/login`, loginPayload, {
    headers: { "Content-Type": "application/json" },
    tags: { endpoint: "auth_login_invalid" },
  });
  loginLatency.add(login.timings.duration);
  check(login, { "login rejects bad credentials": (r) => r.status === 401 || r.status === 429 });

  const me = http.get(`${BASE_URL}/api/v1/identity/me`, { tags: { endpoint: "auth_me_unauth" } });
  check(me, { "me requires auth": (r) => r.status === 401 || r.status === 429 });

  sleep(0.1);
}
