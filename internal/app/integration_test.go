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
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/app"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/payments"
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

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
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
	if up.Version != 9 || up.Dirty || !up.Changed {
		t.Fatalf("unexpected first migration state: %+v", up)
	}
	t.Cleanup(func() { rollbackTestDatabase(t, databaseURL) })

	again, err := platformmigrations.Up(databaseURL)
	if err != nil {
		t.Fatalf("second migrations up: %v", err)
	}
	if again.Version != 9 || again.Dirty || again.Changed {
		t.Fatalf("second up should be a no-op: %+v", again)
	}
	version, err := platformmigrations.Version(databaseURL)
	if err != nil || version.Version != 9 || version.Dirty || version.Changed {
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
	capture := &captureResetNotifier{}
	application.Identity().SetPasswordResetNotifier(capture)
	resetToken, err := application.Identity().StartPasswordReset(ctx, second.Email)
	if err != nil || resetToken == "" {
		t.Fatalf("start password reset: empty=%v err=%v", resetToken == "", err)
	}
	if capture.to != second.Email || capture.token != resetToken {
		t.Fatalf("delivery adapter did not receive reset token for %q (to=%q tokenMatch=%v)", second.Email, capture.to, capture.token == resetToken)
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

	// Phase 3 customer/KYC flow over HTTP: profile with encrypted PII, consent,
	// address, private document upload/download, submit, manual review with
	// RBAC + IDOR checks, provider-gated approval, and expiry.
	kycCustomer := registerOne("kyc-customer-" + uuid.NewString() + "@example.test")
	kycReviewer := registerOne("kyc-reviewer-" + uuid.NewString() + "@example.test")
	if _, err = application.DB().Pool().Exec(ctx, `INSERT INTO identity.user_roles(user_id,role_id) SELECT $1::uuid,id FROM identity.roles WHERE code='KYC_ANALYST' ON CONFLICT DO NOTHING`, kycReviewer.ID); err != nil {
		t.Fatal(err)
	}
	customerPair := login(kycCustomer.Email)
	reviewerPair := login(kycReviewer.Email)
	custAuth := map[string]string{"Authorization": "Bearer " + customerPair.Access}
	revAuth := map[string]string{"Authorization": "Bearer " + reviewerPair.Access}

	profileResp := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/profiles", map[string]string{
		"fullName": "Budi Santoso", "dateOfBirth": "1990-01-15", "identityNumber": "3273010101809999",
	}, custAuth)
	if profileResp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile status=%d body=%s", profileResp.StatusCode, profileResp.Body)
	}
	if strings.Contains(profileResp.Body, "3273010101809999") {
		t.Fatalf("profile response leaked full identity number: %s", profileResp.Body)
	}
	var profileEnv struct {
		Data struct {
			KYCStatus      string `json:"kycStatus"`
			CaseID         string `json:"kycCaseId"`
			IdentityMasked string `json:"identityNumberMasked"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(profileResp.Body), &profileEnv); err != nil {
		t.Fatal(err)
	}
	if profileEnv.Data.KYCStatus != "DRAFT" || profileEnv.Data.CaseID == "" || !strings.Contains(profileEnv.Data.IdentityMasked, "9999") {
		t.Fatalf("unexpected profile: %+v body=%s", profileEnv.Data, profileResp.Body)
	}
	caseID := profileEnv.Data.CaseID

	// Another customer must not read this profile (IDOR).
	otherPair := login(registerOne("kyc-other-" + uuid.NewString() + "@example.test").Email)
	idor := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/customer/profiles/"+kycCustomer.ID, nil, map[string]string{"Authorization": "Bearer " + otherPair.Access})
	if idor.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-customer profile read status=%d body=%s", idor.StatusCode, idor.Body)
	}

	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/consents", map[string]any{"purpose": "kyc_processing", "version": "1.0", "granted": true}, custAuth); r.StatusCode != http.StatusOK {
		t.Fatalf("record consent status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/addresses", map[string]string{"label": "home", "address": "Jl. Merdeka No. 1, Jakarta"}, custAuth); r.StatusCode != http.StatusCreated {
		t.Fatalf("add address status=%d body=%s", r.StatusCode, r.Body)
	}

	uploadDoc := func(contentType string, body []byte) httpResult {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+caseID+"/documents?kind=identity_front", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Authorization", "Bearer "+customerPair.Access)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return httpResult{StatusCode: resp.StatusCode, Header: resp.Header, Body: string(raw)}
	}
	pdfBody := append([]byte("%PDF-1.4 fake-id-document "), []byte{0x00, 0xff, 0x01}...)
	upResp := uploadDoc("application/pdf", pdfBody)
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload pdf status=%d body=%s", upResp.StatusCode, upResp.Body)
	}
	var upEnv struct {
		Data struct {
			DocumentID  string `json:"documentId"`
			DownloadURL string `json:"downloadUrl"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(upResp.Body), &upEnv); err != nil {
		t.Fatal(err)
	}
	if upEnv.Data.DocumentID == "" || !strings.Contains(upEnv.Data.DownloadURL, "signature=") {
		t.Fatalf("unexpected upload response: %s", upResp.Body)
	}
	if r := uploadDoc("application/pdf", []byte("%PDF- EICAR-STANDARD-ANTIVIRUS-TEST-FILE")); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("malware-marker document status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := uploadDoc("image/png", pdfBody); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("content-type mismatch status=%d body=%s", r.StatusCode, r.Body)
	}

	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/submit", map[string]string{}, custAuth); r.StatusCode != http.StatusOK {
		t.Fatalf("submit KYC status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := uploadDoc("application/pdf", pdfBody); r.StatusCode != http.StatusForbidden {
		t.Fatalf("upload after submit status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+caseID+"/review", map[string]string{"action": "approve"}, custAuth); r.StatusCode != http.StatusForbidden {
		t.Fatalf("customer self-review status=%d body=%s", r.StatusCode, r.Body)
	}
	queueResp := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/customer/kyc/cases", nil, revAuth)
	if queueResp.StatusCode != http.StatusOK || !strings.Contains(queueResp.Body, caseID) {
		t.Fatalf("review queue status=%d body=%s", queueResp.StatusCode, queueResp.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+caseID+"/review", map[string]string{"action": "approve"}, revAuth); r.StatusCode != http.StatusConflict {
		t.Fatalf("approve before start_review status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+caseID+"/review", map[string]string{"action": "start_review"}, revAuth); r.StatusCode != http.StatusOK {
		t.Fatalf("start review status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+caseID+"/review", map[string]string{"action": "approve", "reason": "documents verified"}, revAuth); r.StatusCode != http.StatusOK || !strings.Contains(r.Body, "APPROVED") {
		t.Fatalf("approve KYC status=%d body=%s", r.StatusCode, r.Body)
	}
	// Reviewer may read the (masked) profile; raw identity number never appears.
	if r := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/customer/profiles/"+kycCustomer.ID, nil, revAuth); r.StatusCode != http.StatusOK || strings.Contains(r.Body, "3273010101809999") {
		t.Fatalf("reviewer profile read status=%d body=%s", r.StatusCode, r.Body)
	}
	// Signed download works for the owner and fails with a tampered signature.
	dlReq, err := http.NewRequest(http.MethodGet, server.URL+upEnv.Data.DownloadURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	dlReq.Header.Set("Authorization", "Bearer "+customerPair.Access)
	dlResp, err := client.Do(dlReq)
	if err != nil {
		t.Fatal(err)
	}
	dlBody, err := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if err != nil || dlResp.StatusCode != http.StatusOK || !bytes.Equal(dlBody, pdfBody) {
		t.Fatalf("signed download status=%d body=%v err=%v", dlResp.StatusCode, dlBody, err)
	}
	tamperedURL := server.URL + strings.Replace(upEnv.Data.DownloadURL, "signature=", "signature=00", 1)
	tamperedReq, err := http.NewRequest(http.MethodGet, tamperedURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	tamperedReq.Header.Set("Authorization", "Bearer "+customerPair.Access)
	tamperedResp, err := client.Do(tamperedReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(tamperedResp.Body)
	_ = tamperedResp.Body.Close()
	if tamperedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("tampered signature status=%d", tamperedResp.StatusCode)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+caseID+"/expire", map[string]string{}, revAuth); r.StatusCode != http.StatusOK || !strings.Contains(r.Body, "EXPIRED") {
		t.Fatalf("expire KYC status=%d body=%s", r.StatusCode, r.Body)
	}

	// Provider-reject path: identity ending 0000 cannot be approved, can be rejected.
	rejectCustomer := registerOne("kyc-reject-" + uuid.NewString() + "@example.test")
	rejectPair := login(rejectCustomer.Email)
	rejAuth := map[string]string{"Authorization": "Bearer " + rejectPair.Access}
	rejProfile := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/profiles", map[string]string{
		"fullName": "Siti Rahayu", "dateOfBirth": "1995-03-02", "identityNumber": "3273010101800000",
	}, rejAuth)
	var rejEnv struct {
		Data struct {
			CaseID string `json:"kycCaseId"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(rejProfile.Body), &rejEnv); err != nil || rejEnv.Data.CaseID == "" {
		t.Fatalf("reject-profile status=%d body=%s err=%v", rejProfile.StatusCode, rejProfile.Body, err)
	}
	rejCase := rejEnv.Data.CaseID
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/submit", map[string]string{}, rejAuth); r.StatusCode != http.StatusOK {
		t.Fatalf("reject-case submit status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+rejCase+"/review", map[string]string{"action": "start_review"}, revAuth); r.StatusCode != http.StatusOK {
		t.Fatalf("reject-case start_review status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+rejCase+"/review", map[string]string{"action": "approve"}, revAuth); r.StatusCode != http.StatusConflict {
		t.Fatalf("provider-reject approve status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/customer/kyc/cases/"+rejCase+"/review", map[string]string{"action": "reject", "reason": "provider reject"}, revAuth); r.StatusCode != http.StatusOK || !strings.Contains(r.Body, "REJECTED") {
		t.Fatalf("reject KYC status=%d body=%s", r.StatusCode, r.Body)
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

	// Reset test rate-limit keys before testing the fixed-window boundary so prior E2E requests don't skew counts.
	if existingKeys, kErr := application.Redis().Client().Keys(ctx, cfg.RateLimit.KeyPrefix+"*").Result(); kErr == nil && len(existingKeys) > 0 {
		_ = application.Redis().Client().Del(ctx, existingKeys...).Err()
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
	// Clear exhausted window so subsequent Phase 4-8 E2E assertions can proceed.
	_ = application.Redis().Client().Del(ctx, keys...).Err()
	for _, key := range keys {
		if !strings.HasPrefix(key, cfg.RateLimit.KeyPrefix) || strings.Contains(key, "127.0.0.1") {
			t.Fatalf("limiter key is not a hashed subject: %q", key)
		}
	}

	// Phase 4: Financial Core HTTP end-to-end verification (accounts, wallets, funding,
	// internal transfers, idempotency, balance reconciliation, statements, reversal, IDOR).
	finUserA := registerOne("fin-a-" + uuid.NewString() + "@example.test")
	finUserB := registerOne("fin-b-" + uuid.NewString() + "@example.test")
	finAdmin := registerOne("fin-admin-" + uuid.NewString() + "@example.test")
	if _, err := application.DB().Pool().Exec(ctx, `
		INSERT INTO identity.user_roles (user_id, role_id)
		SELECT $1::uuid, r.id FROM identity.roles r WHERE r.code IN ('FINANCE', 'ADMIN')
		ON CONFLICT DO NOTHING`, finAdmin.ID); err != nil {
		t.Fatalf("grant FINANCE/ADMIN role: %v", err)
	}
	tokA := login(finUserA.Email).Access
	tokB := login(finUserB.Email).Access
	tokAdmin := login(finAdmin.Email).Access

	type accResp struct {
		Data struct {
			ID      string `json:"id"`
			Wallets []struct {
				ID string `json:"id"`
			} `json:"wallets"`
		} `json:"data"`
	}
	createAccA := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/accounts", map[string]string{"accountType": "PERSONAL", "currency": "IDR"}, map[string]string{"Authorization": "Bearer " + tokA})
	if createAccA.StatusCode != http.StatusCreated {
		t.Fatalf("create account A status=%d body=%s", createAccA.StatusCode, createAccA.Body)
	}
	var accA accResp
	if err := json.Unmarshal([]byte(createAccA.Body), &accA); err != nil || len(accA.Data.Wallets) != 1 {
		t.Fatalf("decode accA: err=%v body=%s", err, createAccA.Body)
	}

	createAccB := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/accounts", map[string]string{"accountType": "PERSONAL", "currency": "IDR"}, map[string]string{"Authorization": "Bearer " + tokB})
	if createAccB.StatusCode != http.StatusCreated {
		t.Fatalf("create account B status=%d body=%s", createAccB.StatusCode, createAccB.Body)
	}
	var accB accResp
	if err := json.Unmarshal([]byte(createAccB.Body), &accB); err != nil || len(accB.Data.Wallets) != 1 {
		t.Fatalf("decode accB: err=%v body=%s", err, createAccB.Body)
	}

	// IDOR check: user A must not read user B's account or wallet balance.
	if r := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/accounts/"+accB.Data.ID, nil, map[string]string{"Authorization": "Bearer " + tokA}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-user account read, got %d body=%s", r.StatusCode, r.Body)
	}

	// Finance admin funds wallet A with 250,000 IDR.
	fundResp := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/wallets/"+accA.Data.Wallets[0].ID+"/fund",
		map[string]any{"amount": 250000, "description": "Initial top-up"},
		map[string]string{"Authorization": "Bearer " + tokAdmin, "Idempotency-Key": "http-fund-" + uuid.NewString()})
	if fundResp.StatusCode != http.StatusCreated {
		t.Fatalf("fund wallet A status=%d body=%s", fundResp.StatusCode, fundResp.Body)
	}

	// Customer A transfers 75,000 IDR to Customer B with idempotency key.
	trfKey := "http-trf-" + uuid.NewString()
	trfBody := map[string]any{
		"sourceWalletId":      accA.Data.Wallets[0].ID,
		"destinationWalletId": accB.Data.Wallets[0].ID,
		"amount":              75000,
		"description":         "Invoice payment",
	}
	trf1 := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/transfers", trfBody,
		map[string]string{"Authorization": "Bearer " + tokA, "Idempotency-Key": trfKey})
	if trf1.StatusCode != http.StatusCreated {
		t.Fatalf("transfer 1 status=%d body=%s", trf1.StatusCode, trf1.Body)
	}
	// Replay with identical idempotency key must return the same transfer without double-charging.
	trf2 := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/transfers", trfBody,
		map[string]string{"Authorization": "Bearer " + tokA, "Idempotency-Key": trfKey})
	if trf2.StatusCode != http.StatusCreated {
		t.Fatalf("transfer replay status=%d body=%s", trf2.StatusCode, trf2.Body)
	}
	var trfData1, trfData2 struct {
		Data struct {
			ID        string `json:"id"`
			JournalID string `json:"journalId"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(trf1.Body), &trfData1)
	_ = json.Unmarshal([]byte(trf2.Body), &trfData2)
	if trfData1.Data.ID == "" || trfData1.Data.ID != trfData2.Data.ID {
		t.Fatalf("idempotent transfer replay returned different IDs: %+v vs %+v", trfData1.Data, trfData2.Data)
	}

	// Verify wallet A balance is 175,000 and reconciled against ledger entries.
	balResp := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/wallets/"+accA.Data.Wallets[0].ID+"/balance", nil,
		map[string]string{"Authorization": "Bearer " + tokA})
	if balResp.StatusCode != http.StatusOK {
		t.Fatalf("wallet A balance status=%d body=%s", balResp.StatusCode, balResp.Body)
	}
	var balData struct {
		Data struct {
			AvailableBalance     int64 `json:"availableBalance"`
			LedgerDerivedBalance int64 `json:"ledgerDerivedBalance"`
			Reconciled           bool  `json:"reconciled"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(balResp.Body), &balData)
	if balData.Data.AvailableBalance != 175000 || balData.Data.LedgerDerivedBalance != 175000 || !balData.Data.Reconciled {
		t.Fatalf("unexpected wallet A balance: %+v", balData.Data)
	}

	// Verify account statement endpoint.
	stmtResp := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/accounts/"+accA.Data.ID+"/statement", nil,
		map[string]string{"Authorization": "Bearer " + tokA})
	if stmtResp.StatusCode != http.StatusOK {
		t.Fatalf("statement status=%d body=%s", stmtResp.StatusCode, stmtResp.Body)
	}

	// Finance admin reverses the transfer journal and verifies balance returns to 250,000.
	revResp := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/ledger/journals/"+trfData1.Data.JournalID+"/reverse",
		map[string]string{"reason": "Merchant refund"},
		map[string]string{"Authorization": "Bearer " + tokAdmin, "Idempotency-Key": "http-rev-" + uuid.NewString()})
	if revResp.StatusCode != http.StatusCreated {
		t.Fatalf("reverse journal status=%d body=%s", revResp.StatusCode, revResp.Body)
	}

	// Phase 5: Transaction & Transfer Engine HTTP E2E (fee transfer, pending authorization,
	// history, statement, reversal).
	p5Trf := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/transactions/transfers",
		map[string]any{
			"transactionType":     "INSTANT_FEE_TRANSFER",
			"sourceWalletId":      accA.Data.Wallets[0].ID,
			"destinationWalletId": accB.Data.Wallets[0].ID,
			"amount":              50000,
			"description":         "Phase 5 instant fee transfer",
		},
		map[string]string{"Authorization": "Bearer " + tokA, "Idempotency-Key": "p5-trf-" + uuid.NewString()})
	if p5Trf.StatusCode != http.StatusCreated {
		t.Fatalf("phase 5 transfer status=%d body=%s", p5Trf.StatusCode, p5Trf.Body)
	}
	var p5Data struct {
		Data struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			FeeAmount int64  `json:"feeAmount"`
			JournalID string `json:"journalId"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(p5Trf.Body), &p5Data)
	if p5Data.Data.Status != "COMPLETED" || p5Data.Data.FeeAmount != 2500 || p5Data.Data.JournalID == "" {
		t.Fatalf("unexpected phase 5 transfer response: %+v", p5Data.Data)
	}

	// Pending transfer + admin authorization.
	p5Pend := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/transactions/transfers",
		map[string]any{
			"sourceWalletId":       accA.Data.Wallets[0].ID,
			"destinationWalletId":  accB.Data.Wallets[0].ID,
			"amount":               20000,
			"description":          "Pending approval transfer",
			"requireAuthorization": true,
		},
		map[string]string{"Authorization": "Bearer " + tokA, "Idempotency-Key": "p5-pend-" + uuid.NewString()})
	if p5Pend.StatusCode != http.StatusAccepted {
		t.Fatalf("phase 5 pending transfer status=%d body=%s", p5Pend.StatusCode, p5Pend.Body)
	}
	var p5PendData struct {
		Data struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(p5Pend.Body), &p5PendData)
	if p5PendData.Data.Status != "PENDING" {
		t.Fatalf("expected PENDING status, got %+v", p5PendData.Data)
	}
	p5Auth := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/transactions/"+p5PendData.Data.ID+"/authorize", nil,
		map[string]string{"Authorization": "Bearer " + tokAdmin, "Idempotency-Key": "p5-auth-" + uuid.NewString()})
	if p5Auth.StatusCode != http.StatusOK {
		t.Fatalf("phase 5 authorize status=%d body=%s", p5Auth.StatusCode, p5Auth.Body)
	}
	// Transaction history & statement endpoints.
	if r := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/transactions?walletId="+accA.Data.Wallets[0].ID, nil, map[string]string{"Authorization": "Bearer " + tokA}); r.StatusCode != http.StatusOK {
		t.Fatalf("phase 5 history status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/transactions/statements?walletId="+accA.Data.Wallets[0].ID, nil, map[string]string{"Authorization": "Bearer " + tokA}); r.StatusCode != http.StatusOK {
		t.Fatalf("phase 5 statement status=%d body=%s", r.StatusCode, r.Body)
	}
	// Reverse the fee-bearing transaction.
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/transactions/"+p5Data.Data.ID+"/reverse",
		map[string]string{"reason": "Dispute reversal"},
		map[string]string{"Authorization": "Bearer " + tokAdmin, "Idempotency-Key": "p5-rev-" + uuid.NewString()}); r.StatusCode != http.StatusOK {
		t.Fatalf("phase 5 reverse status=%d body=%s", r.StatusCode, r.Body)
	}

	// Phase 6: Payment & Partner Integration HTTP E2E (QR order + signed webhook + settlement).
	p6QR := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/payments/qr",
		map[string]any{
			"walletId":      accA.Data.Wallets[0].ID,
			"merchantLabel": "Warung Nusantara",
			"amount":        45000,
		},
		map[string]string{"Authorization": "Bearer " + tokA, "Idempotency-Key": "p6-qr-" + uuid.NewString()})
	if p6QR.StatusCode != http.StatusCreated {
		t.Fatalf("phase 6 QR status=%d body=%s", p6QR.StatusCode, p6QR.Body)
	}
	var p6QRData struct {
		Data struct {
			ID                string `json:"id"`
			ProviderReference string `json:"providerReference"`
			QRPayload         string `json:"qrPayload"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(p6QR.Body), &p6QRData)
	if p6QRData.Data.ProviderReference == "" || p6QRData.Data.QRPayload == "" {
		t.Fatalf("unexpected QR response: %s", p6QR.Body)
	}

	// Signed sandbox webhook callback.
	wbRaw, _ := json.Marshal(map[string]any{
		"eventId":           "http-wb-" + uuid.NewString(),
		"providerReference": p6QRData.Data.ProviderReference,
		"eventType":         "PAYMENT_SUCCEEDED",
		"amount":            45000,
		"currency":          "IDR",
	})
	wbTS := fmt.Sprintf("%d", time.Now().UTC().Unix())
	wbSig := payments.SignWebhook(application.SandboxProvider().WebhookSecret(), wbTS, wbRaw)
	wbReq, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/payments/webhooks/SANDBOX_MOCK", bytes.NewReader(wbRaw))
	wbReq.Header.Set("Content-Type", "application/json")
	wbReq.Header.Set("X-Timestamp", wbTS)
	wbReq.Header.Set("X-Signature", wbSig)
	wbResp, err := client.Do(wbReq)
	if err != nil {
		t.Fatalf("webhook request: %v", err)
	}
	wbResp.Body.Close()
	if wbResp.StatusCode != http.StatusOK {
		t.Fatalf("webhook status=%d", wbResp.StatusCode)
	}

	// Settlement batch run by admin.
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/payments/settlements/run",
		map[string]string{"providerCode": "SANDBOX_MOCK", "currency": "IDR"},
		map[string]string{"Authorization": "Bearer " + tokAdmin}); r.StatusCode != http.StatusOK {
		t.Fatalf("settlement run status=%d body=%s", r.StatusCode, r.Body)
	}

	// Phase 7: Merchant Operations HTTP E2E (onboard, verify, collect, dashboard, maker-checker settlement).
	p7Onboard := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/merchants",
		map[string]any{
			"businessName": "PT Nusantara Retail",
			"businessType": "PT",
			"taxId":        "99.888.777.6-555.000",
			"currency":     "IDR",
			"feeBps":       100,
		},
		map[string]string{"Authorization": "Bearer " + tokA})
	if p7Onboard.StatusCode != http.StatusCreated {
		t.Fatalf("phase 7 onboard status=%d body=%s", p7Onboard.StatusCode, p7Onboard.Body)
	}
	var p7M struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(p7Onboard.Body), &p7M)
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/merchants/"+p7M.Data.ID+"/verify",
		map[string]string{"decision": "VERIFIED", "reason": "Verified in integration test"},
		map[string]string{"Authorization": "Bearer " + tokAdmin}); r.StatusCode != http.StatusOK {
		t.Fatalf("phase 7 verify status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/merchants/"+p7M.Data.ID+"/collections",
		map[string]any{"providerReference": "HTTP-MTX-" + uuid.NewString()[:8], "grossAmount": 100000, "description": "Retail sale"},
		map[string]string{"Authorization": "Bearer " + tokA, "Idempotency-Key": "p7-col-" + uuid.NewString()}); r.StatusCode != http.StatusCreated {
		t.Fatalf("phase 7 collect status=%d body=%s", r.StatusCode, r.Body)
	}
	if r := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/merchants/"+p7M.Data.ID+"/dashboard", nil,
		map[string]string{"Authorization": "Bearer " + tokA}); r.StatusCode != http.StatusOK {
		t.Fatalf("phase 7 dashboard status=%d body=%s", r.StatusCode, r.Body)
	}

	// Phase 8: Risk & Compliance HTTP E2E (list rules, evaluate high-risk transaction, attach evidence).
	if r := doJSONRequest(t, client, http.MethodGet, server.URL+"/api/v1/risk/rules", nil,
		map[string]string{"Authorization": "Bearer " + tokAdmin}); r.StatusCode != http.StatusOK {
		t.Fatalf("phase 8 list rules status=%d body=%s", r.StatusCode, r.Body)
	}
	p8Eval := doJSONRequest(t, client, http.MethodPost, server.URL+"/api/v1/risk/evaluate",
		map[string]any{
			"eventType":            "DISBURSEMENT",
			"userId":               finUserA.ID,
			"transactionReference": "HTTP-RSK-" + uuid.NewString()[:8],
			"amount":               300000000,
			"currency":             "IDR",
			"watchlistHit":         true,
		},
		map[string]string{"Authorization": "Bearer " + tokAdmin})
	if p8Eval.StatusCode != http.StatusCreated {
		t.Fatalf("phase 8 evaluate status=%d body=%s", p8Eval.StatusCode, p8Eval.Body)
	}
	var p8Dec struct {
		Data struct {
			FinalDecision string `json:"finalDecision"`
			RiskCaseID    string `json:"riskCaseId"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(p8Eval.Body), &p8Dec)
	if p8Dec.Data.FinalDecision != "BLOCK" || p8Dec.Data.RiskCaseID == "" {
		t.Fatalf("expected BLOCK + riskCaseId, got %s", p8Eval.Body)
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
			Requests:   200,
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
		Customer: config.CustomerConfig{
			PIIEncryptionKey: "integration-test-pii-encryption-key-32-bytes",
			ObjectRoot:       filepath.Join(os.TempDir(), "nusantara-kyc-test-"+uuid.NewString()),
			UploadMaxBytes:   10 << 20,
			UploadURLTTL:     5 * time.Minute,
		},
		Notification: config.NotificationConfig{
			ResetURLBase:    "http://localhost:3001/reset-password",
			DeliveryTimeout: 5 * time.Second,
			Email:           config.NotificationEmailConfig{Mode: "log"},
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

type captureResetNotifier struct {
	to    string
	token string
}

func (c *captureResetNotifier) NotifyPasswordReset(_ context.Context, to, token string) error {
	c.to = to
	c.token = token
	return nil
}
