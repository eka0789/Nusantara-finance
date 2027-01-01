package hasura

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
)

const (
	testActionSecret = "unit-test-action-secret-0123456789abcdef"
	testEventSecret  = "unit-test-event-secret-0123456789abcdef"
)

func newTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := &Handler{
		cfg: config.HasuraConfig{Enabled: true, ActionSecret: testActionSecret, EventSecret: testEventSecret},
		log: zerolog.Nop(),
	}
	r := gin.New()
	h.RegisterRoutes(r)
	return r
}

func performJSON(r http.Handler, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestAuthWebhookAnonymousAndMalformedAuthorization(t *testing.T) {
	r := newTestRouter()
	rec := performJSON(r, http.MethodGet, "/internal/hasura/auth", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("missing token status = %d, want 200 anonymous session", rec.Code)
	}
	var anon map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &anon); err != nil {
		t.Fatalf("decode anonymous session: %v", err)
	}
	// Hasura's webhook mode decodes the response as string values only.
	for _, field := range []string{"x-hasura-role", "x-hasura-default-role", "x-hasura-allowed-roles"} {
		if anon[field] != "anonymous" {
			t.Fatalf("anonymous %s = %v (%T), want string \"anonymous\"", field, anon[field], anon[field])
		}
	}
	if _, hasUser := anon["x-hasura-user-id"]; hasUser {
		t.Fatal("anonymous session must not carry x-hasura-user-id")
	}
	rec = performJSON(r, http.MethodGet, "/internal/hasura/auth", nil, map[string]string{"Authorization": "Basic abc"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("non-bearer status = %d, want 401", rec.Code)
	}
	rec = performJSON(r, http.MethodGet, "/internal/hasura/auth", nil, map[string]string{"Authorization": "Bearer "})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("empty bearer status = %d, want 401", rec.Code)
	}
}

func TestActionWebhookRequiresSharedSecretBeforeParsingBody(t *testing.T) {
	r := newTestRouter()
	body := map[string]any{"action": map[string]string{"name": "register"}}
	for _, headers := range []map[string]string{
		nil,
		{"X-Nusantara-Action-Secret": "wrong-secret"},
		{"X-Nusantara-Action-Secret": testActionSecret + "x"},
	} {
		rec := performJSON(r, http.MethodPost, "/internal/hasura/actions", body, headers)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("headers=%v status=%d, want 401", headers, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "invalid action request body") {
			t.Fatalf("body was parsed before secret validation: %s", rec.Body.String())
		}
	}
}

func TestActionWebhookValidatesEnvelope(t *testing.T) {
	r := newTestRouter()
	auth := map[string]string{"X-Nusantara-Action-Secret": testActionSecret}

	rec := performJSON(r, http.MethodPost, "/internal/hasura/actions", nil, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty body status = %d, want 400", rec.Code)
	}
	rec = performJSON(r, http.MethodPost, "/internal/hasura/actions", map[string]any{"input": map[string]any{}}, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing action name status = %d, want 400", rec.Code)
	}
	rec = performJSON(r, http.MethodPost, "/internal/hasura/actions", map[string]any{"action": map[string]string{"name": "dropDatabase"}}, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown action status = %d, want 400", rec.Code)
	}
	var payload actionError
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if payload.Extensions["code"] != "unknown_action" {
		t.Fatalf("unknown action code = %q, want unknown_action", payload.Extensions["code"])
	}
}

func TestAuthenticatedActionRejectsMissingSessionVariables(t *testing.T) {
	r := newTestRouter()
	auth := map[string]string{"X-Nusantara-Action-Secret": testActionSecret}
	for _, action := range []string{"createTransfer", "authorizeTransaction", "reverseTransaction", "assignRole", "decideApproval", "onboardMerchant", "verifyMerchant", "collectPayment"} {
		rec := performJSON(r, http.MethodPost, "/internal/hasura/actions", map[string]any{
			"action":            map[string]string{"name": action},
			"input":             map[string]any{},
			"session_variables": map[string]string{"x-hasura-role": "admin"},
		}, auth)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("action %s without session variables status = %d, want 401 (body %s)", action, rec.Code, rec.Body.String())
		}
		var payload actionError
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode error body: %v", err)
		}
		if payload.Extensions["code"] != "unauthorized" {
			t.Fatalf("action %s code = %q, want unauthorized", action, payload.Extensions["code"])
		}
	}
}

func TestEventWebhookRequiresSecretAndValidEnvelope(t *testing.T) {
	r := newTestRouter()
	valid := map[string]any{
		"id":      "evt-1",
		"trigger": map[string]string{"name": outboxTriggerName},
		"table":   map[string]string{"schema": outboxTableSchema, "name": outboxTableName},
		"event": map[string]any{
			"op": "INSERT",
			"data": map[string]any{"new": map[string]any{
				"event_id": "00000000-0000-0000-0000-000000000001", "aggregate_type": "transaction",
				"aggregate_id": "agg-1", "event_type": "transaction.completed",
			}},
		},
	}
	// Missing or wrong secret is rejected before the body is parsed.
	for _, headers := range []map[string]string{
		nil,
		{eventSecretHeader: "wrong-secret"},
		{eventSecretHeader: testActionSecret}, // action secret must not authenticate events
	} {
		rec := performJSON(r, http.MethodPost, "/internal/hasura/events", valid, headers)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("headers=%v status=%d, want 401", headers, rec.Code)
		}
	}

	auth := map[string]string{eventSecretHeader: testEventSecret}
	rec := performJSON(r, http.MethodPost, "/internal/hasura/events", nil, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty event body status = %d, want 400", rec.Code)
	}

	unexpectedTrigger := map[string]any{
		"id": "evt-2", "trigger": map[string]string{"name": "other_trigger"},
		"table": map[string]string{"schema": outboxTableSchema, "name": outboxTableName},
		"event": map[string]any{"op": "INSERT", "data": map[string]any{"new": map[string]any{}}},
	}
	rec = performJSON(r, http.MethodPost, "/internal/hasura/events", unexpectedTrigger, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unexpected trigger status = %d, want 400", rec.Code)
	}

	updateOp := map[string]any{
		"id": "evt-3", "trigger": map[string]string{"name": outboxTriggerName},
		"table": map[string]string{"schema": outboxTableSchema, "name": outboxTableName},
		"event": map[string]any{"op": "UPDATE", "data": map[string]any{"new": map[string]any{}}},
	}
	rec = performJSON(r, http.MethodPost, "/internal/hasura/events", updateOp, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unexpected operation status = %d, want 400", rec.Code)
	}

	incomplete := map[string]any{
		"id": "evt-4", "trigger": map[string]string{"name": outboxTriggerName},
		"table": map[string]string{"schema": outboxTableSchema, "name": outboxTableName},
		"event": map[string]any{"op": "INSERT", "data": map[string]any{"new": map[string]any{"aggregate_type": "transaction"}}},
	}
	rec = performJSON(r, http.MethodPost, "/internal/hasura/events", incomplete, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("incomplete outbox event status = %d, want 400", rec.Code)
	}
}

func TestInputHelpers(t *testing.T) {
	if got, err := int64Field(map[string]any{"n": float64(9007199254740991)}, "n"); err != nil || got != 9007199254740991 {
		t.Fatalf("float int64 = %d, %v", got, err)
	}
	if got, err := int64Field(map[string]any{"n": "123456789012345"}, "n"); err != nil || got != 123456789012345 {
		t.Fatalf("string int64 = %d, %v", got, err)
	}
	if _, err := int64Field(map[string]any{"n": 1.5}, "n"); err == nil {
		t.Fatal("fractional amount must be rejected")
	}
	if _, err := int64Field(map[string]any{"n": "abc"}, "n"); err == nil {
		t.Fatal("non-numeric amount must be rejected")
	}
	if _, err := int64Field(map[string]any{}, "n"); err == nil {
		t.Fatal("missing amount must be rejected")
	}
	if _, err := int32Field(map[string]any{"n": int64(1 << 40)}, "n"); err == nil {
		t.Fatal("int32 overflow must be rejected")
	}
	if !boolField(map[string]any{"b": "TRUE"}, "b") || boolField(map[string]any{"b": "no"}, "b") {
		t.Fatal("bool coercion mismatch")
	}
	if stringField(map[string]any{"s": float64(1)}, "s") != "" {
		t.Fatal("non-string field must decode as empty")
	}
}

func TestHasuraRoleNameReservesAdminForAdminSecretRequests(t *testing.T) {
	cases := map[string]string{
		"ADMIN":              "platform_admin",
		"admin":              "platform_admin",
		"SUPER_ADMIN":        "super_admin",
		" customer ":         "customer",
		"COMPLIANCE_OFFICER": "compliance_officer",
		"":                   "",
	}
	for input, want := range cases {
		if got := hasuraRoleName(input); got != want {
			t.Fatalf("hasuraRoleName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestBearerToken(t *testing.T) {
	if got := bearerToken("Bearer abc.def"); got != "abc.def" {
		t.Fatalf("bearer = %q", got)
	}
	for _, h := range []string{"", "abc", "Basic abc", "Bearer", "Bearer a b"} {
		if got := bearerToken(h); got != "" {
			t.Fatalf("bearerToken(%q) = %q, want empty", h, got)
		}
	}
}
