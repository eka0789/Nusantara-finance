package identity

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"fmt"
	"testing"
	"time"
)

func TestPasswordHashAndVerification(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword("correct horse battery staple", hash) {
		t.Fatal("correct password rejected")
	}
	if VerifyPassword("incorrect horse battery staple", hash) {
		t.Fatal("incorrect password accepted")
	}
	if VerifyPassword("x", "$argon2id$v=19$m=999999999,t=999,p=9$bad$bad") {
		t.Fatal("malformed expensive hash accepted")
	}
}

func TestAccessTokenValidationRejectsTamperingAndWrongAudience(t *testing.T) {
	secret := "unit-test-jwt-secret-with-at-least-32-bytes"
	raw, err := SignAccess(secret, "issuer", "audience", "user-1", "session-1", "tenant-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p, err := VerifyAccess(secret, "issuer", "audience", raw)
	if err != nil || p.UserID != "user-1" || p.SessionID != "session-1" || p.TenantID != "tenant-1" {
		t.Fatalf("principal=%+v err=%v", p, err)
	}
	if _, err = VerifyAccess(secret, "issuer", "other-audience", raw); err == nil {
		t.Fatal("wrong audience accepted")
	}
	// Tamper a fully significant signature character. (The final base64url
	// character carries padding bits, so flipping it may decode identically
	// and made this test flaky.)
	tampered := []byte(raw)
	pos := len(tampered) - 5
	if tampered[pos] == 'A' {
		tampered[pos] = 'B'
	} else {
		tampered[pos] = 'A'
	}
	if _, err = VerifyAccess(secret, "issuer", "audience", string(tampered)); err == nil {
		t.Fatal("tampered token accepted")
	}
	if _, err = VerifyAccess("a-different-secret-with-at-least-32-bytes", "issuer", "audience", raw); err == nil {
		t.Fatal("token verified with wrong secret")
	}
}

func TestMFASecretEncryptionAndTOTPReplayWindow(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	now := time.Unix(59, 0)
	code := totpCode(secret, now)
	step, ok := VerifyTOTP(secret, code, now, -1)
	if !ok || step != now.Unix()/30 {
		t.Fatalf("valid TOTP rejected: step=%d ok=%v", step, ok)
	}
	if _, ok = VerifyTOTP(secret, code, now, step); ok {
		t.Fatal("replayed TOTP accepted")
	}
	if _, ok = VerifyTOTP(secret, "not-a-code", now, -1); ok {
		t.Fatal("malformed TOTP accepted")
	}
	sealed, err := EncryptSecret("test-key-material", secret)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := DecryptSecret("test-key-material", sealed)
	if err != nil || opened != secret {
		t.Fatalf("decrypt=%q err=%v", opened, err)
	}
	if _, err = DecryptSecret("different-key-material", sealed); err == nil {
		t.Fatal("wrong encryption key accepted")
	}
}

func totpCode(secret string, now time.Time) string {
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
