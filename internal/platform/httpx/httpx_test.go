package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func testContext(method, target, body, contentType string) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	c.Request = req
	SetRequestID(c, "test-request-id")
	return c, rec
}

type samplePayload struct {
	FullName string `json:"full_name" validate:"required,min=2,max=100"`
	Email    string `json:"email" validate:"required,email"`
	ID       string `json:"id" validate:"required,uuid4"`
	Role     string `json:"role" validate:"oneof=customer merchant"`
	Age      int    `json:"age" validate:"gte=17"`
}

func validPayload() samplePayload {
	return samplePayload{
		FullName: "Siti Rahma",
		Email:    "siti@example.com",
		ID:       uuid.NewString(),
		Role:     "customer",
		Age:      20,
	}
}

func TestDecodeAndValidateJSONAcceptsValidRequest(t *testing.T) {
	payload := validPayload()
	body, _ := json.Marshal(payload)
	c, _ := testContext(http.MethodPost, "/", string(body), "application/json; charset=utf-8")
	var got samplePayload
	if appErr := DecodeAndValidateJSON(c, &got, 1<<20); appErr != nil {
		t.Fatalf("unexpected error: %v", appErr)
	}
	if got != payload {
		t.Fatalf("payload mismatch: got %+v want %+v", got, payload)
	}
}

func TestDecodeAndValidateJSONReportsValidationDetails(t *testing.T) {
	payload := validPayload()
	payload.FullName = "A"
	payload.Email = "not-an-email"
	payload.ID = "not-a-uuid"
	payload.Role = "admin"
	payload.Age = 16
	body, _ := json.Marshal(payload)
	c, rec := testContext(http.MethodPost, "/", string(body), "application/json")
	var got samplePayload
	appErr := DecodeAndValidateJSON(c, &got, 1<<20)
	if appErr == nil || appErr.Status != http.StatusBadRequest || appErr.Code != CodeValidation {
		t.Fatalf("expected validation error, got %#v", appErr)
	}
	WriteError(c, appErr)

	var envelope struct {
		Error struct {
			Code    string             `json:"code"`
			Message string             `json:"message"`
			Details []ValidationDetail `json:"details"`
		} `json:"error"`
		Meta Meta `json:"meta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if envelope.Error.Code != CodeValidation || envelope.Meta.RequestID != "test-request-id" {
		t.Fatalf("unexpected envelope: %+v", envelope)
	}
	if len(envelope.Error.Details) != 5 {
		t.Fatalf("expected 5 validation details, got %+v", envelope.Error.Details)
	}
	for i := 1; i < len(envelope.Error.Details); i++ {
		if envelope.Error.Details[i-1].Field > envelope.Error.Details[i].Field {
			t.Fatalf("details are not sorted: %+v", envelope.Error.Details)
		}
	}
	fields := make(map[string]bool)
	for _, detail := range envelope.Error.Details {
		fields[detail.Field] = true
		if detail.Message == "" {
			t.Fatalf("empty validation message: %+v", detail)
		}
	}
	for _, want := range []string{"full_name", "email", "id", "role", "age"} {
		if !fields[want] {
			t.Fatalf("missing validation detail for %s", want)
		}
	}
}

func TestDecodeAndValidateJSONRejectsBadRequests(t *testing.T) {
	valid, _ := json.Marshal(validPayload())
	tests := []struct {
		name        string
		body        string
		contentType string
		maxBytes    int64
		wantStatus  int
		wantCode    string
	}{
		{"wrong content type", string(valid), "text/plain", 1 << 20, http.StatusUnsupportedMediaType, CodeUnsupportedMedia},
		{"missing content type", string(valid), "", 1 << 20, http.StatusUnsupportedMediaType, CodeUnsupportedMedia},
		{"empty body", "", "application/json", 1 << 20, http.StatusBadRequest, CodeBadRequest},
		{"malformed JSON", "{", "application/json", 1 << 20, http.StatusBadRequest, CodeBadRequest},
		{"unknown field", `{"unknown":"value"}`, "application/json", 1 << 20, http.StatusBadRequest, CodeBadRequest},
		{"trailing JSON", string(valid) + `{"extra":true}`, "application/json", 1 << 20, http.StatusBadRequest, CodeBadRequest},
		{"wrong JSON type", `{"full_name":5}`, "application/json", 1 << 20, http.StatusBadRequest, CodeBadRequest},
		{"declared body too large", string(valid), "application/json", 10, http.StatusRequestEntityTooLarge, CodePayloadTooLarge},
		{"streamed body too large", string(valid), "application/json", 10, http.StatusRequestEntityTooLarge, CodePayloadTooLarge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := testContext(http.MethodPost, "/", tc.body, tc.contentType)
			if strings.Contains(tc.name, "streamed") {
				c.Request.ContentLength = -1
			}
			var got samplePayload
			appErr := DecodeAndValidateJSON(c, &got, tc.maxBytes)
			if appErr == nil {
				t.Fatalf("expected an error")
			}
			if appErr.Status != tc.wantStatus || appErr.Code != tc.wantCode {
				t.Fatalf("got status=%d code=%s, want status=%d code=%s (%s)", appErr.Status, appErr.Code, tc.wantStatus, tc.wantCode, appErr.Message)
			}
		})
	}
}

func TestDecodeAndValidateJSONAcceptsProblemJSONContentType(t *testing.T) {
	body, _ := json.Marshal(validPayload())
	c, _ := testContext(http.MethodPost, "/", string(body), "application/vnd.api+json")
	var got samplePayload
	if appErr := DecodeAndValidateJSON(c, &got, 1<<20); appErr != nil {
		t.Fatalf("unexpected error: %v", appErr)
	}
}

func TestWriteErrorHidesUnknownInternalDetails(t *testing.T) {
	c, rec := testContext(http.MethodGet, "/", "", "")
	WriteError(c, errors.New("password=super-secret connection refused at 10.0.0.5"))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("got status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, secret := range []string{"super-secret", "10.0.0.5", "connection refused"} {
		if strings.Contains(body, secret) {
			t.Fatalf("response leaked internal detail %q: %s", secret, body)
		}
	}
	var envelope ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if envelope.Error.Code != CodeInternal || envelope.Error.Message == "" {
		t.Fatalf("unexpected error body: %+v", envelope.Error)
	}
	if envelope.Meta.RequestID != "test-request-id" {
		t.Fatalf("unexpected meta: %+v", envelope.Meta)
	}
}

func TestWriteErrorPreservesSafeDetailsAndDoesNotOverwrite(t *testing.T) {
	c, rec := testContext(http.MethodGet, "/", "", "")
	WriteError(c, Validation([]ValidationDetail{{Field: "email", Message: "is required"}}))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"VALIDATION_ERROR"`) {
		t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body.String())
	}

	before := rec.Body.String()
	WriteError(c, errors.New("second error"))
	if rec.Body.String() != before {
		t.Fatalf("response was overwritten after it was written")
	}
}

func TestRespondWritesSuccessEnvelope(t *testing.T) {
	c, rec := testContext(http.MethodGet, "/", "", "")
	Respond(c, http.StatusOK, map[string]string{"status": "ok"})
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d", rec.Code)
	}
	var envelope struct {
		Data map[string]string `json:"data"`
		Meta Meta              `json:"meta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if envelope.Data["status"] != "ok" || envelope.Meta.RequestID != "test-request-id" || envelope.Meta.Timestamp.IsZero() {
		t.Fatalf("unexpected envelope: %+v", envelope)
	}
}
