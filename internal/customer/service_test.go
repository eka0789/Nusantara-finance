package customer

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestSignedURLRoundTripAndTamper(t *testing.T) {
	key := []byte("test-signing-key-at-least-32-bytes-long")
	exp := time.Now().Add(5 * time.Minute).Truncate(time.Second)
	sig := signed(key, "download", "object-key", exp)
	if !verifySigned(key, "download", "object-key", sig, exp) {
		t.Fatal("valid signature rejected (regression: verify used wrong expiry)")
	}
	if verifySigned(key, "download", "object-key", sig, exp.Add(time.Minute)) {
		t.Fatal("signature accepted for a different expiry")
	}
	if verifySigned(key, "download", "other-key", sig, exp) {
		t.Fatal("signature accepted for a different object")
	}
	tampered := "0" + sig[1:]
	if verifySigned(key, "download", "object-key", tampered, exp) {
		t.Fatal("tampered signature accepted")
	}
}

func TestTransition(t *testing.T) {
	valid := [][2]string{
		{"DRAFT", "SUBMITTED"},
		{"SUBMITTED", "UNDER_REVIEW"}, {"SUBMITTED", "NEEDS_CORRECTION"}, {"SUBMITTED", "REJECTED"},
		{"UNDER_REVIEW", "APPROVED"}, {"UNDER_REVIEW", "REJECTED"}, {"UNDER_REVIEW", "NEEDS_CORRECTION"},
		{"NEEDS_CORRECTION", "SUBMITTED"}, {"NEEDS_CORRECTION", "REJECTED"},
		{"APPROVED", "EXPIRED"},
	}
	for _, tc := range valid {
		if !transition(tc[0], tc[1]) {
			t.Errorf("transition %s -> %s should be allowed", tc[0], tc[1])
		}
	}
	invalid := [][2]string{
		{"DRAFT", "APPROVED"}, {"DRAFT", "UNDER_REVIEW"},
		{"SUBMITTED", "APPROVED"},
		{"REJECTED", "SUBMITTED"}, {"EXPIRED", "SUBMITTED"},
		{"APPROVED", "SUBMITTED"},
	}
	for _, tc := range invalid {
		if transition(tc[0], tc[1]) {
			t.Errorf("transition %s -> %s should be denied", tc[0], tc[1])
		}
	}
}

func TestMockProviderDecisions(t *testing.T) {
	p := MockProvider{}
	cases := map[string]string{
		"1234567890129999": "approve",
		"1234567890120000": "reject",
		"1234567890123456": "review",
	}
	for number, want := range cases {
		res, err := p.Check(context.Background(), number, "case")
		if err != nil || res.Decision != want {
			t.Fatalf("number ending %s: got %+v err=%v want %s", number[len(number)-4:], res, err, want)
		}
	}
}

func TestValidateDocumentAndDetect(t *testing.T) {
	if err := validateDocument("application/pdf", 100, 1000); err != nil {
		t.Fatal(err)
	}
	for _, ct := range []string{"text/plain", "application/pdf; charset=binary", ""} {
		// ParseMediaType strips parameters, so the charset form is valid;
		// only genuinely disallowed types must fail.
		err := validateDocument(ct, 100, 1000)
		if ct == "application/pdf; charset=binary" && err != nil {
			t.Errorf("pdf with parameters should pass: %v", err)
		}
		if ct != "application/pdf; charset=binary" && err == nil {
			t.Errorf("content type %q should be rejected", ct)
		}
	}
	if err := validateDocument("image/png", 0, 1000); err == nil {
		t.Fatal("zero size accepted")
	}
	if err := validateDocument("image/png", 2000, 1000); err == nil {
		t.Fatal("oversize accepted")
	}
	if got := httpDetect([]byte("%PDF-1.4 body")); got != "application/pdf" {
		t.Fatalf("pdf detect = %q", got)
	}
	if got := httpDetect([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}); got != "image/png" {
		t.Fatalf("png detect = %q", got)
	}
	if got := httpDetect([]byte("plain text")); got != "" {
		t.Fatalf("unknown detect = %q", got)
	}
}

func TestLocalPrivateStoreRoundTripAndTraversal(t *testing.T) {
	store, err := NewLocalPrivateStore(t.TempDir(), "test-signing-key-at-least-32-bytes-long")
	if err != nil {
		t.Fatal(err)
	}
	key, err := randomObjectKey()
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte{0x25, 0x50, 0x44, 0x46, 0x2d, 0x00, 0xff, 0x01}
	if err := store.Put(key, bytes.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(key, bytes.NewReader(payload)); err == nil {
		t.Fatal("overwrite of existing object accepted")
	}
	rc, err := store.Open(key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("round trip mismatch: %v %v", got, err)
	}
	for _, bad := range []string{"../escape", "a/b", `a\b`, "short"} {
		if _, err := store.Open(bad); err == nil {
			t.Errorf("path traversal key %q accepted", bad)
		}
	}
	exp := time.Now().Add(time.Minute)
	sig := store.Sign("download", key, exp)
	if !store.Verify("download", key, sig, exp) {
		t.Fatal("store signature does not verify")
	}
	if store.Verify("download", key, strings.Repeat("0", 64), exp) {
		t.Fatal("bogus signature verified")
	}
}

func TestNewServiceRejectsBadDeps(t *testing.T) {
	if _, err := NewService(nil, nil, "short", nil, nil, 0, 0); err == nil {
		t.Fatal("invalid dependencies accepted")
	}
}
