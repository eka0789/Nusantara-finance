package app_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/json"
	"errors"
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
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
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
	if up.Version != 2 || up.Dirty || !up.Changed {
		t.Fatalf("unexpected first migration state: %+v", up)
	}
	t.Cleanup(func() { rollbackTestDatabase(t, databaseURL) })

	again, err := platformmigrations.Up(databaseURL)
	if err != nil {
		t.Fatalf("second migrations up: %v", err)
	}
	if again.Version != 2 || again.Dirty || again.Changed {
		t.Fatalf("second up should be a no-op: %+v", again)
	}
	version, err := platformmigrations.Version(databaseURL)
	if err != nil || version.Version != 2 || version.Dirty || version.Changed {
		t.Fatalf("unexpected version state: %+v err=%v", version, err)
	}

	schemas := findFoundationSchemas(t, ctx, conn)
	if len(schemas) != len(foundationSchemas) {
		t.Fatalf("expected %d foundation schemas, got %v", len(foundationSchemas), schemas)
	}

	// Roll back one migration and verify the schema boundaries are gone.
	down, err := platformmigrations.Steps(databaseURL, -int(up.Version))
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

	// IAM integration/security checks: client-supplied IDs cannot change the
	// authenticated subject, customers cannot assign privileged roles, and a
	// reused refresh token revokes its complete session.
	var first, second struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	}
	registerOne := func(email string) struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	} {
		t.Helper()
		body := map[string]string{"email": email, "password": "integration-password-strong-1"}
		resp := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/identity/register", body, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("register status=%d body=%s", resp.StatusCode, resp.Body)
		}
		var envelope struct {
			Data struct {
				ID    string `json:"id"`
				Email string `json:"email"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}
	first = registerOne("iam-first-" + uuid.NewString() + "@example.test")
	second = registerOne("iam-second-" + uuid.NewString() + "@example.test")
	login := func(email string) struct {
		Access    string `json:"accessToken"`
		Refresh   string `json:"refreshToken"`
		SessionID string `json:"sessionId"`
	} {
		t.Helper()
		resp := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/identity/login", map[string]string{"email": email, "password": "integration-password-strong-1"}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("login status=%d body=%s", resp.StatusCode, resp.Body)
		}
		var envelope struct {
			Data struct {
				Access    string `json:"accessToken"`
				Refresh   string `json:"refreshToken"`
				SessionID string `json:"sessionId"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}
	pair := login(first.Email)
	me := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/identity/me?userId="+second.ID, nil, map[string]string{"Authorization": "Bearer " + pair.Access})
	if me.StatusCode != http.StatusOK || !strings.Contains(me.Body, first.Email) || strings.Contains(me.Body, second.Email) {
		t.Fatalf("IDOR subject override: status=%d body=%s", me.StatusCode, me.Body)
	}
	escalation := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/identity/roles/assign", map[string]string{"userId": second.ID, "roleCode": "SUPER_ADMIN"}, map[string]string{"Authorization": "Bearer " + pair.Access})
	if escalation.StatusCode != http.StatusForbidden {
		t.Fatalf("customer privilege escalation status=%d body=%s", escalation.StatusCode, escalation.Body)
	}
	rotated := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/identity/refresh", map[string]string{"refreshToken": pair.Refresh}, nil)
	if rotated.StatusCode != http.StatusOK {
		t.Fatalf("refresh status=%d body=%s", rotated.StatusCode, rotated.Body)
	}
	reuse := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/identity/refresh", map[string]string{"refreshToken": pair.Refresh}, nil)
	if reuse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("refresh reuse status=%d body=%s", reuse.StatusCode, reuse.Body)
	}
	var rotatedEnvelope struct {
		Data struct {
			Access string `json:"accessToken"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(rotated.Body), &rotatedEnvelope); err != nil {
		t.Fatal(err)
	}
	revoked := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/identity/me", nil, map[string]string{"Authorization": "Bearer " + rotatedEnvelope.Data.Access})
	if revoked.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused refresh did not revoke session: %d %s", revoked.StatusCode, revoked.Body)
	}
	for _, userID := range []string{first.ID, second.ID} {
		if _, err = application.DB().Pool().Exec(ctx, `INSERT INTO identity.user_roles(user_id,role_id) SELECT $1::uuid,id FROM identity.roles WHERE code='SUPER_ADMIN' ON CONFLICT DO NOTHING`, userID); err != nil {
			t.Fatal(err)
		}
	}
	firstAdmin, secondAdmin := login(first.Email), login(second.Email)
	maker, err := application.Identity().ValidatePrincipal(ctx, firstAdmin.Access)
	if err != nil {
		t.Fatal(err)
	}
	checker, err := application.Identity().ValidatePrincipal(ctx, secondAdmin.Access)
	if err != nil {
		t.Fatal(err)
	}
	approvalID, err := application.Identity().AssignRole(ctx, maker, second.ID, "AUDITOR", "")
	if err != nil {
		t.Fatalf("create maker-checker approval: %v", err)
	}
	if err = application.Identity().DecideApproval(ctx, maker, approvalID, true); err == nil {
		t.Fatal("maker approved their own request")
	}
	if err = application.Identity().DecideApproval(ctx, checker, approvalID, true); err != nil {
		t.Fatalf("checker approval: %v", err)
	}
	var auditorAssigned bool
	if err = application.DB().Pool().QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identity.user_roles ur JOIN identity.roles r ON r.id=ur.role_id WHERE ur.user_id=$1::uuid AND r.code='AUDITOR')`, second.ID).Scan(&auditorAssigned); err != nil || !auditorAssigned {
		t.Fatalf("checker did not apply role: assigned=%v err=%v", auditorAssigned, err)
	}
	tenantID := uuid.NewString()
	if _, err = application.DB().Pool().Exec(ctx, `INSERT INTO identity.tenants(id,name,slug) VALUES($1::uuid,'IAM test tenant',$2)`, tenantID, "iam-test-"+tenantID[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err = application.DB().Pool().Exec(ctx, `UPDATE identity.users SET tenant_id=$1::uuid WHERE id IN ($2::uuid,$3::uuid)`, tenantID, first.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	tenantPair := login(first.Email)
	tenantAdmin, err := application.Identity().ValidatePrincipal(ctx, tenantPair.Access)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = application.Identity().AssignRole(ctx, tenantAdmin, second.ID, "SUPER_ADMIN", tenantID); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("tenant-scoped SUPER_ADMIN grant was not denied: %v", err)
	}
	if _, err = application.Identity().GrantPermission(ctx, tenantAdmin, "AUDITOR", "admin.manage", tenantID); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("tenant-scoped global permission change was not denied: %v", err)
	}
	mfaSecret, err := application.Identity().EnrollMFA(ctx, maker)
	if err != nil {
		t.Fatalf("enroll MFA: %v", err)
	}
	if err = application.Identity().ConfirmMFA(ctx, maker, testTOTP(mfaSecret, time.Now())); err != nil {
		t.Fatalf("confirm MFA: %v", err)
	}
	if _, err = application.Identity().EnrollMFA(ctx, maker); !errors.Is(err, identity.ErrConflict) {
		t.Fatalf("enabled MFA was replaced without a recovery flow: %v", err)
	}
	if _, err = application.Identity().Login(ctx, first.Email, "integration-password-strong-1", "", "", "", "", ""); !errors.Is(err, identity.ErrMFARequired) {
		t.Fatalf("login without MFA: %v", err)
	}
	if _, err = application.Identity().Login(ctx, first.Email, "integration-password-strong-1", testTOTP(mfaSecret, time.Now().Add(30*time.Second)), "", "", "", ""); err != nil {
		t.Fatalf("login with MFA: %v", err)
	}
	for i := 0; i < 5; i++ {
		if _, err = application.Identity().Login(ctx, second.Email, "wrong-password-attempt", "", "", "", "", ""); !errors.Is(err, identity.ErrInvalidCredentials) {
			t.Fatalf("failed login %d: %v", i+1, err)
		}
	}
	if _, err = application.Identity().Login(ctx, second.Email, "integration-password-strong-1", "", "", "", "", ""); !errors.Is(err, identity.ErrLocked) {
		t.Fatalf("account lockout missing: %v", err)
	}
	resetToken, err := application.Identity().StartPasswordReset(ctx, second.Email)
	if err != nil || resetToken == "" {
		t.Fatalf("start password reset: empty=%v err=%v", resetToken == "", err)
	}
	if err = application.Identity().CompletePasswordReset(ctx, resetToken, "replacement-password-strong-2"); err != nil {
		t.Fatalf("complete password reset: %v", err)
	}
	if _, err = application.Identity().Login(ctx, second.Email, "integration-password-strong-1", "", "", "", "", ""); !errors.Is(err, identity.ErrInvalidCredentials) {
		t.Fatalf("old password survived reset: %v", err)
	}
	if _, err = application.Identity().Login(ctx, second.Email, "replacement-password-strong-2", "", "", "", "", ""); err != nil {
		t.Fatalf("new password login: %v", err)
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

	// Real Redis-backed fixed-window limit: configured number allowed, next rejected.
	for i := 0; i < cfg.RateLimit.Requests; i++ {
		resp := doRequest(t, client, http.MethodGet, server.URL+"/api/v1")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("API request #%d status=%d body=%s", i+1, resp.StatusCode, resp.Body)
		}
		wantRemaining := fmt.Sprintf("%d", cfg.RateLimit.Requests-1-i)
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
	if len(keys) < 1 {
		t.Fatal("expected Redis-backed limiter keys")
	}
	for _, key := range keys {
		if !strings.HasPrefix(key, cfg.RateLimit.KeyPrefix) || strings.Contains(key, "127.0.0.1") {
			t.Fatalf("limiter key is not a hashed subject: %q", key)
		}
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
			Requests:   8,
			Window:     time.Minute,
			FailClosed: true,
			KeyPrefix:  "nf:test:" + uuid.NewString()[:8] + ":",
		},
		Identity: config.IdentityConfig{
			JWTSecret:        "integration-test-signing-secret-at-least-32-bytes",
			TokenPepper:      "integration-test-token-pepper-at-least-16-bytes",
			MFAEncryptionKey: "integration-test-mfa-encryption-key",
			Issuer:           "nusantara-finance-api-test",
			Audience:         "nusantara-finance-clients-test",
			AccessTTL:        15 * time.Minute,
			RefreshTTL:       24 * time.Hour,
			SessionTTL:       24 * time.Hour,
			LockoutAttempts:  5,
			LockoutDuration:  15 * time.Minute,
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

func doJSONRequest(t *testing.T, client *http.Client, method, target string, body any, headers map[string]string) httpResult {
	t.Helper()
	var content []byte
	if body != nil {
		var err error
		content, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, target, bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return httpResult{StatusCode: resp.StatusCode, Header: resp.Header, Body: string(raw)}
}

func testTOTP(secret string, now time.Time) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	var counter [8]byte
	step := uint64(now.Unix() / 30)
	for i := 7; i >= 0; i-- {
		counter[i] = byte(step)
		step >>= 8
	}
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	value := (uint32(sum[offset])&127)<<24 | uint32(sum[offset+1])<<16 | uint32(sum[offset+2])<<8 | uint32(sum[offset+3])
	return fmt.Sprintf("%06d", value%1_000_000)
}
