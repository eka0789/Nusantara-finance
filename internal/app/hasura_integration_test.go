package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/app"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
)

const (
	hasuraTestActionSecret = "integration-hasura-action-secret-0123456789"
	hasuraTestEventSecret  = "integration-hasura-event-secret-0123456789"
)

// TestIntegrationHasuraBridge exercises the Go side of the Hasura layer with
// real PostgreSQL: the auth webhook resolves roles from the database, Actions
// re-check the server-side session and validate shared secrets, and Event
// Trigger deliveries are recorded idempotently.
func TestIntegrationHasuraBridge(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	redisURL := os.Getenv("TEST_REDIS_URL")
	if databaseURL == "" || redisURL == "" {
		t.Skip("set TEST_DATABASE_URL and TEST_REDIS_URL to run PostgreSQL/Redis integration tests")
	}
	assertDedicatedTestDatabase(t, databaseURL)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if _, err := platformmigrations.Up(databaseURL); err != nil {
		t.Fatalf("migrations up: %v", err)
	}
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect with pgx: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	cfg := integrationConfig(databaseURL, redisURL)
	cfg.RateLimit.Enabled = false
	cfg.Hasura = config.HasuraConfig{Enabled: true, ActionSecret: hasuraTestActionSecret, EventSecret: hasuraTestEventSecret}
	application, err := app.New(ctx, cfg, zerolog.Nop())
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = application.Close() })
	server := httptest.NewServer(application.Handler())
	t.Cleanup(server.Close)
	client := &http.Client{Timeout: 10 * time.Second}

	email := "hasura-" + uuid.NewString() + "@example.com"
	password := "integration-password-strong-1"
	rec := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/identity/register", map[string]string{"email": email, "password": password}, nil)
	if rec.StatusCode != http.StatusCreated {
		t.Fatalf("register status=%d body=%s", rec.StatusCode, rec.Body)
	}
	var loginEnvelope struct {
		Data struct {
			AccessToken string `json:"accessToken"`
			SessionID   string `json:"sessionId"`
			Refresh     string `json:"refreshToken"`
		} `json:"data"`
	}
	rec = doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/identity/login", map[string]string{"email": email, "password": password}, nil)
	if rec.StatusCode != http.StatusOK {
		t.Fatalf("login status=%d body=%s", rec.StatusCode, rec.Body)
	}
	if err := json.Unmarshal([]byte(rec.Body), &loginEnvelope); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	if loginEnvelope.Data.AccessToken == "" || loginEnvelope.Data.SessionID == "" {
		t.Fatalf("login did not return a session: %s", rec.Body)
	}
	var userID string
	if err := conn.QueryRow(ctx, `SELECT id::text FROM identity.users WHERE email_normalized=$1`, strings.ToLower(email)).Scan(&userID); err != nil {
		t.Fatalf("lookup user: %v", err)
	}

	// --- auth webhook ---------------------------------------------------------
	authHook := func(token string, requestedRole ...string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, server.URL+"/internal/hasura/auth", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if len(requestedRole) > 0 {
			req.Header.Set("X-Hasura-Role", requestedRole[0])
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("auth webhook request: %v", err)
		}
		defer resp.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body
	}
	anonStatus, anonVars := authHook("")
	if anonStatus != http.StatusOK || anonVars["x-hasura-default-role"] != "anonymous" {
		t.Fatalf("auth without token status=%d vars=%v, want anonymous session", anonStatus, anonVars)
	}
	if _, hasUser := anonVars["x-hasura-user-id"]; hasUser {
		t.Fatalf("anonymous session leaked a user id: %v", anonVars)
	}
	if _, hasSession := anonVars["x-hasura-session-id"]; hasSession {
		t.Fatalf("anonymous session leaked a session id: %v", anonVars)
	}
	if status, _ := authHook(loginEnvelope.Data.AccessToken + "tampered"); status != http.StatusUnauthorized {
		t.Fatalf("auth with tampered token status=%d, want 401", status)
	}
	status, vars := authHook(loginEnvelope.Data.AccessToken)
	if status != http.StatusOK {
		t.Fatalf("auth webhook status=%d body=%v", status, vars)
	}
	if vars["x-hasura-user-id"] != userID {
		t.Fatalf("x-hasura-user-id=%v, want %s", vars["x-hasura-user-id"], userID)
	}
	if vars["x-hasura-default-role"] != "customer" || vars["x-hasura-role"] != "customer" {
		t.Fatalf("auth webhook role variables = %v, want customer default and effective role", vars)
	}
	if vars["x-hasura-session-id"] != loginEnvelope.Data.SessionID {
		t.Fatalf("x-hasura-session-id=%v, want %s", vars["x-hasura-session-id"], loginEnvelope.Data.SessionID)
	}
	if vars["x-hasura-allowed-roles"] != "customer" {
		t.Fatalf("allowed roles=%v, want \"customer\"", vars["x-hasura-allowed-roles"])
	}
	// Requesting a role the user does not hold is rejected.
	if status, _ := authHook(loginEnvelope.Data.AccessToken, "operations"); status != http.StatusUnauthorized {
		t.Fatalf("auth with unheld requested role status=%d, want 401", status)
	}
	if status, _ := authHook(loginEnvelope.Data.AccessToken, "admin"); status != http.StatusUnauthorized {
		t.Fatalf("auth with reserved admin role status=%d, want 401", status)
	}

	// Granting a second, more privileged role keeps customer as the default
	// (least privilege) while exposing the union of roles.
	if _, err := conn.Exec(ctx, `INSERT INTO identity.user_roles(user_id, role_id) SELECT $1::uuid, id FROM identity.roles WHERE code='OPERATIONS' ON CONFLICT DO NOTHING`, userID); err != nil {
		t.Fatalf("grant operations role: %v", err)
	}
	status, vars = authHook(loginEnvelope.Data.AccessToken)
	if status != http.StatusOK {
		t.Fatalf("auth webhook after role grant status=%d", status)
	}
	if vars["x-hasura-default-role"] != "customer" || vars["x-hasura-role"] != "customer" {
		t.Fatalf("default role escalated to %v after adding operations", vars["x-hasura-default-role"])
	}
	if vars["x-hasura-allowed-roles"] != "customer,operations" {
		t.Fatalf("allowed roles after grant=%v, want \"customer,operations\"", vars["x-hasura-allowed-roles"])
	}
	// A held role may be selected explicitly.
	status, vars = authHook(loginEnvelope.Data.AccessToken, "operations")
	if status != http.StatusOK || vars["x-hasura-role"] != "operations" || vars["x-hasura-default-role"] != "customer" {
		t.Fatalf("selected operations role status=%d vars=%v, want effective operations with customer default", status, vars)
	}

	// --- action webhook -------------------------------------------------------
	postAction := func(payload any, headers map[string]string) httpResult {
		t.Helper()
		return doJSONRequest(t, client, http.MethodPost, server.URL+"/internal/hasura/actions", payload, headers)
	}
	postEvent := func(payload any, headers map[string]string) httpResult {
		t.Helper()
		return doJSONRequest(t, client, http.MethodPost, server.URL+"/internal/hasura/events", payload, headers)
	}
	authHeader := map[string]string{"X-Nusantara-Action-Secret": hasuraTestActionSecret}
	actionBody := map[string]any{
		"action":            map[string]string{"name": "login"},
		"input":             map[string]any{"email": email, "password": password},
		"session_variables": map[string]string{"x-hasura-role": "anonymous"},
	}
	if resp := postAction(actionBody, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("action without secret status=%d, want 401", resp.StatusCode)
	}
	resp := postAction(actionBody, authHeader)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login action status=%d body=%s", resp.StatusCode, resp.Body)
	}
	var tokenPair struct {
		AccessToken string `json:"accessToken"`
		SessionID   string `json:"sessionId"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &tokenPair); err != nil || tokenPair.AccessToken == "" || tokenPair.SessionID == "" {
		t.Fatalf("login action body=%s err=%v", resp.Body, err)
	}
	// Wrong password must surface as a domain error, not a 500.
	badLogin := map[string]any{
		"action":            map[string]string{"name": "login"},
		"input":             map[string]any{"email": email, "password": "wrong-password-123456"},
		"session_variables": map[string]string{"x-hasura-role": "anonymous"},
	}
	resp = postAction(badLogin, authHeader)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(resp.Body, "invalid_credentials") {
		t.Fatalf("bad login action status=%d body=%s", resp.StatusCode, resp.Body)
	}

	// Authenticated action: a forged session variable must be rejected even
	// though the user id is real.
	forged := map[string]any{
		"action": map[string]string{"name": "createTransfer"},
		"input": map[string]any{
			"sourceWalletId": uuid.NewString(), "destinationWalletId": uuid.NewString(), "amount": "1000",
		},
		"session_variables": map[string]string{
			"x-hasura-user-id": userID, "x-hasura-session-id": uuid.NewString(), "x-hasura-role": "admin",
		},
	}
	resp = postAction(forged, authHeader)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(resp.Body, `"code":"unauthorized"`) {
		t.Fatalf("forged session action status=%d body=%s", resp.StatusCode, resp.Body)
	}
	// A live session passes the bridge and reaches domain validation.
	live := map[string]any{
		"action": map[string]string{"name": "createTransfer"},
		"input": map[string]any{
			"sourceWalletId": uuid.NewString(), "destinationWalletId": uuid.NewString(), "amount": "1000", "idempotencyKey": "hasura-" + uuid.NewString(),
		},
		"session_variables": map[string]string{
			"x-hasura-user-id": userID, "x-hasura-session-id": loginEnvelope.Data.SessionID, "x-hasura-role": "customer",
		},
	}
	resp = postAction(live, authHeader)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusInternalServerError {
		t.Fatalf("live session action status=%d body=%s", resp.StatusCode, resp.Body)
	}
	// The action re-validated the session, so the refreshed token from the
	// action login is also acceptable.
	live["session_variables"] = map[string]string{
		"x-hasura-user-id": userID, "x-hasura-session-id": tokenPair.SessionID, "x-hasura-role": "customer",
	}
	resp = postAction(live, authHeader)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusInternalServerError {
		t.Fatalf("second live session action status=%d body=%s", resp.StatusCode, resp.Body)
	}

	// --- event trigger webhook ------------------------------------------------
	var eventUUID string
	if err := conn.QueryRow(ctx, `INSERT INTO platform.outbox_events(aggregate_type, aggregate_id, event_type, payload) VALUES ('transaction', $1, 'transaction.completed', '{}'::jsonb) RETURNING event_id::text`, "agg-"+uuid.NewString()).Scan(&eventUUID); err != nil {
		t.Fatalf("insert outbox event: %v", err)
	}
	eventPayload := map[string]any{
		"id":      uuid.NewString(),
		"trigger": map[string]string{"name": "outbox_event_created"},
		"table":   map[string]string{"schema": "platform", "name": "outbox_events"},
		"event": map[string]any{
			"op": "INSERT",
			"data": map[string]any{"new": map[string]any{
				"event_id": eventUUID, "aggregate_type": "transaction", "aggregate_id": "agg-1", "event_type": "transaction.completed",
			}},
		},
	}
	resp = postEvent(eventPayload, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("event without secret status=%d, want 401", resp.StatusCode)
	}
	// The action secret must not authenticate event deliveries.
	resp = postEvent(eventPayload, authHeader)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("event with action secret status=%d, want 401", resp.StatusCode)
	}
	eventHeader := map[string]string{"X-Hasura-Event-Secret": hasuraTestEventSecret}
	resp = postEvent(eventPayload, eventHeader)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("event delivery status=%d body=%s", resp.StatusCode, resp.Body)
	}
	var first map[string]any
	_ = json.Unmarshal([]byte(resp.Body), &first)
	// Replay is idempotent: same receipt, single row.
	resp = postEvent(eventPayload, eventHeader)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("event replay status=%d body=%s", resp.StatusCode, resp.Body)
	}
	var second map[string]any
	_ = json.Unmarshal([]byte(resp.Body), &second)
	if first["deliveryId"] != second["deliveryId"] {
		t.Fatalf("replay created a new delivery: %v vs %v", first["deliveryId"], second["deliveryId"])
	}
	var count int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM platform.event_trigger_deliveries WHERE event_id=$1::uuid AND trigger_name='outbox_event_created'`, eventUUID).Scan(&count); err != nil {
		t.Fatalf("count deliveries: %v", err)
	}
	if count != 1 {
		t.Fatalf("delivery rows=%d, want 1", count)
	}

	// Revoking the session makes the auth webhook reject the token immediately.
	if _, err := conn.Exec(ctx, `UPDATE identity.sessions SET revoked_at=now() WHERE id IN ($1::uuid, $2::uuid)`, loginEnvelope.Data.SessionID, tokenPair.SessionID); err != nil {
		t.Fatalf("revoke session: %v", err)
	}
	if status, _ := authHook(loginEnvelope.Data.AccessToken); status != http.StatusUnauthorized {
		t.Fatalf("auth after session revocation status=%d, want 401", status)
	}
	resp = postAction(live, authHeader)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("action after session revocation status=%d body=%s", resp.StatusCode, resp.Body)
	}
}
