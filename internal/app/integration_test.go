package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/app"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
)

var foundationSchemas = []string{
	"accounts", "administration", "audit", "compliance", "customers", "identity",
	"ledger", "lending", "merchants", "notifications", "payments", "platform",
	"reconciliation", "risk", "settlement", "transactions",
}

type apiEnvelope struct {
	Data  json.RawMessage `json:"data"`
	Error struct {
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Details json.RawMessage `json:"details"`
	} `json:"error"`
	Meta struct {
		RequestID string    `json:"requestId"`
		Timestamp time.Time `json:"timestamp"`
	} `json:"meta"`
}

func TestIntegrationMigrationsApplicationAndDependencies(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	redisURL := os.Getenv("TEST_REDIS_URL")
	if databaseURL == "" || redisURL == "" {
		t.Skip("set TEST_DATABASE_URL and TEST_REDIS_URL to run PostgreSQL/Redis integration tests")
	}
	assertDedicatedTestDatabase(t, databaseURL)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Start from a clean test database. If an earlier run was interrupted in a
	// dirty state, fail loudly rather than guessing at data recovery.
	state, err := platformmigrations.Version(databaseURL)
	if err != nil {
		t.Fatalf("read initial migration version: %v", err)
	}
	if state.Dirty {
		t.Fatalf("test database is in a dirty migration state at version %d", state.Version)
	}
	if state.Version > 0 {
		if _, err := platformmigrations.Steps(databaseURL, -int(state.Version)); err != nil {
			t.Fatalf("reset test database migrations: %v", err)
		}
	}

	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect with pgx: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	// Up, idempotent Up, Version.
	up, err := platformmigrations.Up(databaseURL)
	if err != nil {
		t.Fatalf("migrations up: %v", err)
	}
	if up.Version != 1 || up.Dirty || !up.Changed {
		t.Fatalf("unexpected first migration state: %+v", up)
	}
	t.Cleanup(func() { rollbackTestDatabase(t, databaseURL) })

	again, err := platformmigrations.Up(databaseURL)
	if err != nil {
		t.Fatalf("second migrations up: %v", err)
	}
	if again.Version != 1 || again.Dirty || again.Changed {
		t.Fatalf("second up should be a no-op: %+v", again)
	}
	version, err := platformmigrations.Version(databaseURL)
	if err != nil || version.Version != 1 || version.Dirty || version.Changed {
		t.Fatalf("unexpected version state: %+v err=%v", version, err)
	}

	schemas := findFoundationSchemas(t, ctx, conn)
	if len(schemas) != len(foundationSchemas) {
		t.Fatalf("expected %d foundation schemas, got %v", len(foundationSchemas), schemas)
	}

	// Roll back one migration and verify the schema boundaries are gone.
	down, err := platformmigrations.Steps(databaseURL, -1)
	if err != nil {
		t.Fatalf("migration down: %v", err)
	}
	if down.Version != 0 || down.Dirty || !down.Changed {
		t.Fatalf("unexpected down state: %+v", down)
	}
	if remaining := findFoundationSchemas(t, ctx, conn); len(remaining) != 0 {
		t.Fatalf("schemas remained after rollback: %v", remaining)
	}

	// Apply again for the live application test.
	if _, err := platformmigrations.Up(databaseURL); err != nil {
		t.Fatalf("re-apply migrations: %v", err)
	}

	cfg := integrationConfig(databaseURL, redisURL)
	application, err := app.New(ctx, cfg, zerolog.Nop())
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = application.Close() })

	server := httptest.NewServer(application.Handler())
	t.Cleanup(server.Close)
	client := &http.Client{Timeout: 5 * time.Second}

	// Readiness with real PostgreSQL and Redis.
	rec := doRequest(t, client, http.MethodGet, server.URL+"/health/ready")
	if rec.StatusCode != http.StatusOK {
		t.Fatalf("ready status=%d body=%s", rec.StatusCode, rec.Body)
	}
	var ready struct {
		Data struct {
			Status string            `json:"status"`
			Checks map[string]string `json:"checks"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(rec.Body), &ready); err != nil {
		t.Fatalf("decode readiness: %v", err)
	}
	if ready.Data.Status != "ready" || ready.Data.Checks["postgres"] != "up" || ready.Data.Checks["redis"] != "up" {
		t.Fatalf("unexpected readiness: %+v", ready.Data)
	}

	// Exercise the real connection pools concurrently under the race detector.
	const workers = 12
	var wg sync.WaitGroup
	errCh := make(chan error, workers*2)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var one int
			if err := application.DB().Pool().QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
				errCh <- fmt.Errorf("postgres query: one=%d err=%w", one, err)
				return
			}
			if err := application.Redis().Ping(ctx); err != nil {
				errCh <- fmt.Errorf("redis ping: %w", err)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Real Redis-backed fixed-window limit: 3 allowed, fourth rejected.
	for i := 0; i < 3; i++ {
		resp := doRequest(t, client, http.MethodGet, server.URL+"/api/v1")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("API request #%d status=%d body=%s", i+1, resp.StatusCode, resp.Body)
		}
		wantRemaining := fmt.Sprintf("%d", 2-i)
		if got := resp.Header.Get("X-RateLimit-Remaining"); got != wantRemaining {
			t.Fatalf("request #%d remaining=%q want=%q", i+1, got, wantRemaining)
		}
	}
	limited := doRequest(t, client, http.MethodGet, server.URL+"/api/v1")
	if limited.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("limited request status=%d body=%s", limited.StatusCode, limited.Body)
	}
	if limited.Header.Get("Retry-After") == "" || limited.Header.Get("X-RateLimit-Remaining") != "0" {
		t.Fatalf("unexpected limited headers: %v", limited.Header)
	}
	var limitedEnvelope apiEnvelope
	if err := json.Unmarshal([]byte(limited.Body), &limitedEnvelope); err != nil {
		t.Fatalf("decode limited response: %v", err)
	}
	if limitedEnvelope.Error.Code != "RATE_LIMITED" {
		t.Fatalf("unexpected limited error: %+v", limitedEnvelope.Error)
	}

	keys, err := application.Redis().Client().Keys(ctx, cfg.RateLimit.KeyPrefix+"*").Result()
	if err != nil {
		t.Fatalf("list limiter keys: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("expected one limiter key, got %v", keys)
	}
	if !strings.HasPrefix(keys[0], cfg.RateLimit.KeyPrefix) || strings.Contains(keys[0], "127.0.0.1") {
		t.Fatalf("limiter key is not a hashed subject: %q", keys[0])
	}

	// Losing PostgreSQL must make readiness fail but liveness stay healthy.
	application.DB().Close()
	degraded := doRequest(t, client, http.MethodGet, server.URL+"/health/ready")
	if degraded.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("degraded readiness status=%d body=%s", degraded.StatusCode, degraded.Body)
	}
	var degradedEnvelope apiEnvelope
	if err := json.Unmarshal([]byte(degraded.Body), &degradedEnvelope); err != nil {
		t.Fatalf("decode degraded readiness: %v", err)
	}
	var degradedDetails struct {
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(degradedEnvelope.Error.Details, &degradedDetails); err != nil {
		t.Fatalf("decode degraded details: %v", err)
	}
	if degradedDetails.Checks["postgres"] != "down" || degradedDetails.Checks["redis"] != "up" {
		t.Fatalf("unexpected degraded checks: %v", degradedDetails.Checks)
	}
	if strings.Contains(degraded.Body, "closed pool") || strings.Contains(degraded.Body, "password") {
		t.Fatalf("readiness leaked dependency details: %s", degraded.Body)
	}
	live := doRequest(t, client, http.MethodGet, server.URL+"/health/live")
	if live.StatusCode != http.StatusOK {
		t.Fatalf("liveness failed while dependency was down: %d", live.StatusCode)
	}

	if err := application.Close(); err != nil {
		t.Fatalf("application close: %v", err)
	}
}

func integrationConfig(databaseURL, redisURL string) config.Config {
	return config.Config{
		App: config.AppConfig{
			Name:           "nusantara-finance-api",
			Environment:    config.EnvTest,
			LogLevel:       "error",
			StartupTimeout: 10 * time.Second,
		},
		HTTP: config.HTTPConfig{
			Host:               "127.0.0.1",
			Port:               18080,
			ReadHeaderTimeout:  5 * time.Second,
			ReadTimeout:        15 * time.Second,
			WriteTimeout:       15 * time.Second,
			IdleTimeout:        60 * time.Second,
			ShutdownTimeout:    5 * time.Second,
			MaxBodyBytes:       1 << 20,
			CORSAllowedOrigins: []string{"https://app.example.com"},
		},
		Health: config.HealthConfig{CheckTimeout: 2 * time.Second},
		Database: config.DatabaseConfig{
			URL:             databaseURL,
			MaxConns:        5,
			MinConns:        1,
			MaxConnLifetime: time.Minute,
			MaxConnIdleTime: time.Minute,
			ConnectTimeout:  5 * time.Second,
		},
		Redis: config.RedisConfig{
			URL:            redisURL,
			ConnectTimeout: 2 * time.Second,
			ReadTimeout:    2 * time.Second,
			WriteTimeout:   2 * time.Second,
		},
		RateLimit: config.RateLimitConfig{
			Enabled:    true,
			Requests:   3,
			Window:     time.Minute,
			FailClosed: true,
			KeyPrefix:  "nf:test:" + uuid.NewString()[:8] + ":",
		},
	}
}

func assertDedicatedTestDatabase(t *testing.T, databaseURL string) {
	t.Helper()
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if !strings.HasSuffix(name, "_test") {
		t.Fatalf("refusing to run destructive migration tests against database %q (name must end in _test)", name)
	}
}

func findFoundationSchemas(t *testing.T, ctx context.Context, conn *pgx.Conn) []string {
	t.Helper()
	rows, err := conn.Query(ctx, `
		SELECT schema_name::text
		FROM information_schema.schemata
		WHERE schema_name = ANY($1::text[])
		ORDER BY schema_name`, foundationSchemas)
	if err != nil {
		t.Fatalf("query schemas: %v", err)
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan schema: %v", err)
		}
		found = append(found, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate schemas: %v", err)
	}
	return found
}

func rollbackTestDatabase(t *testing.T, databaseURL string) {
	t.Helper()
	state, err := platformmigrations.Version(databaseURL)
	if err != nil {
		t.Logf("cleanup: read migration version: %v", err)
		return
	}
	if state.Version > 0 && !state.Dirty {
		if _, err := platformmigrations.Steps(databaseURL, -int(state.Version)); err != nil {
			t.Logf("cleanup: roll back test migrations: %v", err)
		}
	}
}

type httpResult struct {
	StatusCode int
	Header     http.Header
	Body       string
}

func doRequest(t *testing.T, client *http.Client, method, target string) httpResult {
	t.Helper()
	req, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return httpResult{StatusCode: resp.StatusCode, Header: resp.Header, Body: string(body)}
}
