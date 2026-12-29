package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/health"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/ratelimit"
)

type limiterFunc func(ctx context.Context, subject string) (ratelimit.Decision, error)

func (f limiterFunc) Allow(ctx context.Context, subject string) (ratelimit.Decision, error) {
	return f(ctx, subject)
}

type testEnvelope struct {
	Data  json.RawMessage `json:"data"`
	Error struct {
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Details json.RawMessage `json:"details"`
	} `json:"error"`
	Meta httpx.Meta `json:"meta"`
}

func testConfig() config.Config {
	return config.Config{
		App: config.AppConfig{
			Name:        "nusantara-finance-api",
			Environment: config.EnvTest,
			LogLevel:    "info",
		},
		HTTP: config.HTTPConfig{
			Host:               "127.0.0.1",
			Port:               8080,
			MaxBodyBytes:       1 << 20,
			CORSAllowedOrigins: []string{"https://app.example.com"},
		},
		Health: config.HealthConfig{CheckTimeout: time.Second},
		RateLimit: config.RateLimitConfig{
			Enabled:    false,
			Requests:   100,
			Window:     time.Minute,
			FailClosed: true,
			KeyPrefix:  "test:",
		},
	}
}

func healthyChecker() *health.Checker {
	return health.NewChecker(time.Second,
		health.Probe{Name: "postgres", Check: func(context.Context) error { return nil }},
		health.Probe{Name: "redis", Check: func(context.Context) error { return nil }},
	)
}

func newTestRouter(t *testing.T, cfg config.Config, checker *health.Checker, limiter ratelimit.Limiter, log zerolog.Logger) *gin.Engine {
	t.Helper()
	router, err := NewRouter(Dependencies{Config: cfg, Logger: log, Health: checker, RateLimiter: limiter})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	return router
}

func performRequest(router http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func decodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) testEnvelope {
	t.Helper()
	var envelope testEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body=%s", err, rec.Body.String())
	}
	return envelope
}

func TestRouterNewRequiresDependencies(t *testing.T) {
	cfg := testConfig()
	if _, err := NewRouter(Dependencies{Config: cfg, Logger: zerolog.Nop(), Health: nil}); err == nil {
		t.Fatal("expected an error for nil health checker")
	}
	cfg.RateLimit.Enabled = true
	if _, err := NewRouter(Dependencies{Config: cfg, Logger: zerolog.Nop(), Health: healthyChecker(), RateLimiter: nil}); err == nil {
		t.Fatal("expected an error for nil rate limiter when rate limiting is enabled")
	}
}

func TestLivenessResponseAndSecurityHeaders(t *testing.T) {
	router := newTestRouter(t, testConfig(), healthyChecker(), nil, zerolog.Nop())
	rec := performRequest(router, http.MethodGet, "/health/live", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatal("missing X-Request-ID header")
	}
	if _, err := uuid.Parse(rec.Header().Get("X-Request-ID")); err != nil {
		t.Fatalf("generated request ID is not a UUID: %q", rec.Header().Get("X-Request-ID"))
	}
	checks := map[string]string{
		"X-Content-Type-Options":            "nosniff",
		"X-Frame-Options":                   "DENY",
		"Referrer-Policy":                   "no-referrer",
		"Cross-Origin-Opener-Policy":        "same-origin",
		"Cross-Origin-Resource-Policy":      "same-origin",
		"Cache-Control":                     "no-store",
		"Content-Security-Policy":           "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
		"X-Permitted-Cross-Domain-Policies": "none",
	}
	for header, want := range checks {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s=%q, want %q", header, got, want)
		}
	}
	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("HSTS should not be sent outside production, got %q", got)
	}

	envelope := decodeEnvelope(t, rec)
	var data struct {
		Status  string `json:"status"`
		Service string `json:"service"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if data.Status != "ok" || data.Service != "nusantara-finance-api" || data.Version == "" {
		t.Fatalf("unexpected liveness data: %+v", data)
	}
	if envelope.Meta.RequestID != rec.Header().Get("X-Request-ID") || envelope.Meta.Timestamp.IsZero() {
		t.Fatalf("unexpected meta: %+v", envelope.Meta)
	}
}

func TestProductionAddsHSTS(t *testing.T) {
	cfg := testConfig()
	cfg.App.Environment = config.EnvProduction
	router := newTestRouter(t, cfg, healthyChecker(), nil, zerolog.Nop())
	rec := performRequest(router, http.MethodGet, "/health/live", nil)
	if got := rec.Header().Get("Strict-Transport-Security"); got != "max-age=31536000; includeSubDomains" {
		t.Fatalf("unexpected HSTS header %q", got)
	}
}

func TestRequestIDPreservesValidAndReplacesInvalid(t *testing.T) {
	router := newTestRouter(t, testConfig(), healthyChecker(), nil, zerolog.Nop())

	valid := "client-request-123"
	rec := performRequest(router, http.MethodGet, "/health/live", map[string]string{"X-Request-ID": valid})
	if rec.Header().Get("X-Request-ID") != valid {
		t.Fatalf("valid request ID was not preserved: %q", rec.Header().Get("X-Request-ID"))
	}
	if envelope := decodeEnvelope(t, rec); envelope.Meta.RequestID != valid {
		t.Fatalf("meta request ID mismatch: %q", envelope.Meta.RequestID)
	}

	for _, invalid := range []string{"bad id with spaces", strings.Repeat("a", 65), "inject\nnewline"} {
		rec = performRequest(router, http.MethodGet, "/health/live", map[string]string{"X-Request-ID": invalid})
		got := rec.Header().Get("X-Request-ID")
		if got == invalid || len(got) != 36 {
			t.Fatalf("invalid request ID %q was not replaced: %q", invalid, got)
		}
		if _, err := uuid.Parse(got); err != nil {
			t.Fatalf("replacement request ID is not a UUID: %q", got)
		}
	}
}

func TestReadinessHealthyAndDegraded(t *testing.T) {
	router := newTestRouter(t, testConfig(), healthyChecker(), nil, zerolog.Nop())
	rec := performRequest(router, http.MethodGet, "/health/ready", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("healthy readiness status=%d body=%s", rec.Code, rec.Body.String())
	}
	envelope := decodeEnvelope(t, rec)
	var data struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		t.Fatalf("decode readiness: %v", err)
	}
	if data.Status != "ready" || data.Checks["postgres"] != "up" || data.Checks["redis"] != "up" {
		t.Fatalf("unexpected readiness data: %+v", data)
	}

	downChecker := health.NewChecker(time.Second,
		health.Probe{Name: "postgres", Check: func(context.Context) error { return nil }},
		health.Probe{Name: "redis", Check: func(context.Context) error {
			return errors.New("dial tcp redis-secret-host:6379: connection refused")
		}},
	)
	router = newTestRouter(t, testConfig(), downChecker, nil, zerolog.Nop())
	rec = performRequest(router, http.MethodGet, "/health/ready", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("degraded readiness status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "redis-secret-host") || strings.Contains(rec.Body.String(), "connection refused") {
		t.Fatalf("readiness leaked dependency error: %s", rec.Body.String())
	}
	envelope = decodeEnvelope(t, rec)
	if envelope.Error.Code != httpx.CodeServiceUnavail || envelope.Meta.RequestID == "" {
		t.Fatalf("unexpected degraded envelope: %+v", envelope)
	}
	var details struct {
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(envelope.Error.Details, &details); err != nil {
		t.Fatalf("decode details: %v", err)
	}
	if details.Checks["postgres"] != "up" || details.Checks["redis"] != "down" {
		t.Fatalf("unexpected readiness details: %+v", details.Checks)
	}

	// Liveness must remain 200 when a dependency is down.
	live := performRequest(router, http.MethodGet, "/health/live", nil)
	if live.Code != http.StatusOK {
		t.Fatalf("liveness changed with dependency health: %d", live.Code)
	}
}

func TestNotFoundAndMethodNotAllowedUseEnvelope(t *testing.T) {
	router := newTestRouter(t, testConfig(), healthyChecker(), nil, zerolog.Nop())

	rec := performRequest(router, http.MethodGet, "/does-not-exist", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("not found status=%d body=%s", rec.Code, rec.Body.String())
	}
	envelope := decodeEnvelope(t, rec)
	if envelope.Error.Code != httpx.CodeNotFound || envelope.Meta.RequestID == "" || rec.Header().Get("X-Request-ID") == "" {
		t.Fatalf("unexpected 404 envelope: %+v headers=%v", envelope, rec.Header())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("security headers missing from 404 response")
	}

	rec = performRequest(router, http.MethodPost, "/health/live", nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method not allowed status=%d body=%s", rec.Code, rec.Body.String())
	}
	envelope = decodeEnvelope(t, rec)
	if envelope.Error.Code != httpx.CodeMethodNotAllowed || envelope.Meta.RequestID == "" {
		t.Fatalf("unexpected 405 envelope: %+v", envelope)
	}
}

func TestAPIInfoAndRateLimit(t *testing.T) {
	cfg := testConfig()
	cfg.RateLimit.Enabled = true
	cfg.RateLimit.Requests = 2

	var calls atomic.Int32
	limiter := limiterFunc(func(_ context.Context, subject string) (ratelimit.Decision, error) {
		call := calls.Add(1)
		if !strings.HasPrefix(subject, "ip:") {
			t.Errorf("unexpected limiter subject: %q", subject)
		}
		return ratelimit.Decision{
			Allowed:    call <= 2,
			Limit:      2,
			Remaining:  max(2-int(call), 0),
			ResetAfter: 1500 * time.Millisecond,
		}, nil
	})
	router := newTestRouter(t, cfg, healthyChecker(), limiter, zerolog.Nop())

	// Probes are never rate limited.
	for i := 0; i < 4; i++ {
		rec := performRequest(router, http.MethodGet, "/health/live", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("health probe was limited: %d", rec.Code)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("health probes called the limiter")
	}

	for i := 1; i <= 2; i++ {
		rec := performRequest(router, http.MethodGet, "/api/v1", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("API call #%d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("X-RateLimit-Limit") != "2" || rec.Header().Get("X-RateLimit-Reset") == "" {
			t.Fatalf("missing rate limit headers: %v", rec.Header())
		}
		envelope := decodeEnvelope(t, rec)
		var data struct {
			Service string `json:"service"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(envelope.Data, &data); err != nil || data.Service != "nusantara-finance-api" || data.Version == "" {
			t.Fatalf("unexpected API info: %+v err=%v", data, err)
		}
	}

	rec := performRequest(router, http.MethodGet, "/api/v1", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limited status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") != "2" || rec.Header().Get("X-RateLimit-Remaining") != "0" {
		t.Fatalf("unexpected limited headers: %v", rec.Header())
	}
	envelope := decodeEnvelope(t, rec)
	if envelope.Error.Code != httpx.CodeRateLimited {
		t.Fatalf("unexpected error code: %+v", envelope.Error)
	}
	var details struct {
		RetryAfterSeconds int `json:"retryAfterSeconds"`
	}
	if err := json.Unmarshal(envelope.Error.Details, &details); err != nil || details.RetryAfterSeconds != 2 {
		t.Fatalf("unexpected 429 details: %+v err=%v", details, err)
	}
}

func TestRateLimiterFailureFailClosedAndOpen(t *testing.T) {
	limiter := limiterFunc(func(context.Context, string) (ratelimit.Decision, error) {
		return ratelimit.Decision{}, errors.New("redis-secret-host unavailable")
	})

	for _, failClosed := range []bool{true, false} {
		cfg := testConfig()
		cfg.RateLimit.Enabled = true
		cfg.RateLimit.FailClosed = failClosed
		router := newTestRouter(t, cfg, healthyChecker(), limiter, zerolog.Nop())
		rec := performRequest(router, http.MethodGet, "/api/v1", nil)

		wantStatus := http.StatusOK
		if failClosed {
			wantStatus = http.StatusServiceUnavailable
		}
		if rec.Code != wantStatus {
			t.Fatalf("failClosed=%v: status=%d want=%d body=%s", failClosed, rec.Code, wantStatus, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "redis-secret-host") {
			t.Fatalf("response leaked limiter error: %s", rec.Body.String())
		}
		if failClosed {
			if envelope := decodeEnvelope(t, rec); envelope.Error.Code != httpx.CodeServiceUnavail {
				t.Fatalf("unexpected fail-closed error: %+v", envelope.Error)
			}
		}
	}
}

func TestCORSAllowsOnlyConfiguredOrigins(t *testing.T) {
	cfg := testConfig()
	cfg.RateLimit.Enabled = true
	var calls atomic.Int32
	limiter := limiterFunc(func(context.Context, string) (ratelimit.Decision, error) {
		calls.Add(1)
		return ratelimit.Decision{Allowed: true, Limit: 10, Remaining: 9, ResetAfter: time.Minute}, nil
	})
	router := newTestRouter(t, cfg, healthyChecker(), limiter, zerolog.Nop())

	preflight := performRequest(router, http.MethodOptions, "/api/v1", map[string]string{
		"Origin":                         "https://app.example.com",
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "Authorization, Content-Type",
	})
	if preflight.Code != http.StatusNoContent {
		t.Fatalf("preflight status=%d body=%s", preflight.Code, preflight.Body.String())
	}
	if preflight.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatalf("missing allow-origin header: %v", preflight.Header())
	}
	if !strings.Contains(preflight.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("missing allow-headers: %q", preflight.Header().Get("Access-Control-Allow-Headers"))
	}
	if !strings.Contains(preflight.Header().Get("Access-Control-Allow-Methods"), "POST") {
		t.Fatalf("missing allow-methods: %q", preflight.Header().Get("Access-Control-Allow-Methods"))
	}
	if preflight.Header().Get("Vary") != "Origin" {
		t.Fatalf("unexpected Vary: %q", preflight.Header().Get("Vary"))
	}
	if calls.Load() != 0 {
		t.Fatal("preflight should not consume a rate limit request")
	}

	allowed := performRequest(router, http.MethodGet, "/api/v1", map[string]string{"Origin": "https://app.example.com"})
	if allowed.Code != http.StatusOK || allowed.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatalf("allowed origin failed: status=%d headers=%v", allowed.Code, allowed.Header())
	}
	if allowed.Header().Get("Access-Control-Expose-Headers") != "X-Request-ID" {
		t.Fatalf("missing expose headers: %v", allowed.Header())
	}

	disallowed := performRequest(router, http.MethodGet, "/api/v1", map[string]string{"Origin": "https://evil.example.com"})
	if disallowed.Code != http.StatusForbidden {
		t.Fatalf("disallowed origin status=%d body=%s", disallowed.Code, disallowed.Body.String())
	}
	if disallowed.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disallowed origin received allow-origin header")
	}
	envelope := decodeEnvelope(t, disallowed)
	if envelope.Error.Code != httpx.CodeOriginNotAllowed {
		t.Fatalf("unexpected CORS error: %+v", envelope.Error)
	}
}

func TestRecoveryReturnsSafeEnvelopeAndDoesNotLogPanicValue(t *testing.T) {
	var logs bytes.Buffer
	log := zerolog.New(&logs)
	router := newTestRouter(t, testConfig(), healthyChecker(), nil, log)
	router.GET("/panic-test", func(*gin.Context) {
		panic("top-secret-panic-value")
	})

	rec := performRequest(router, http.MethodGet, "/panic-test", map[string]string{"X-Request-ID": "panic-request-1"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status=%d body=%s", rec.Code, rec.Body.String())
	}
	envelope := decodeEnvelope(t, rec)
	if envelope.Error.Code != httpx.CodeInternal || envelope.Meta.RequestID != "panic-request-1" {
		t.Fatalf("unexpected panic envelope: %+v", envelope)
	}
	if strings.Contains(rec.Body.String(), "top-secret-panic-value") {
		t.Fatalf("panic value leaked to response: %s", rec.Body.String())
	}
	logText := logs.String()
	if strings.Contains(logText, "top-secret-panic-value") {
		t.Fatalf("panic value leaked to logs: %s", logText)
	}
	if !strings.Contains(logText, "panic recovered") || !strings.Contains(logText, "panic-request-1") {
		t.Fatalf("panic was not logged with context: %s", logText)
	}
	if strings.Count(logText, "\n") < 2 {
		t.Fatalf("expected panic log and access log, got: %s", logText)
	}
}
