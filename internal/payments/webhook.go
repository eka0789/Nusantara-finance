package payments

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

const DefaultWebhookTolerance = 5 * time.Minute

// SignWebhook computes the hex-encoded HMAC-SHA256 signature over "<timestamp>.<rawBody>".
func SignWebhook(secret, timestampHeader string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestampHeader))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(rawBody)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature performs a constant-time HMAC-SHA256 verification.
func VerifyWebhookSignature(secret, timestampHeader, signatureHeader string, rawBody []byte) error {
	sig := strings.TrimSpace(signatureHeader)
	sig = strings.TrimPrefix(sig, "sha256=")
	if secret == "" || sig == "" {
		return ErrInvalidWebhookSignature
	}
	expected := SignWebhook(secret, timestampHeader, rawBody)
	expectedBytes, err1 := hex.DecodeString(expected)
	gotBytes, err2 := hex.DecodeString(sig)
	if err1 != nil || err2 != nil || !hmac.Equal(expectedBytes, gotBytes) {
		return ErrInvalidWebhookSignature
	}
	return nil
}

// ValidateWebhookTimestamp parses an RFC3339 or Unix-seconds timestamp and
// verifies it falls within ±tolerance of now.
func ValidateWebhookTimestamp(raw string, now time.Time, tolerance time.Duration) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, ErrStaleWebhookTimestamp
	}
	if tolerance <= 0 {
		tolerance = DefaultWebhookTolerance
	}
	var ts time.Time
	if unixSec, err := strconv.ParseInt(raw, 10, 64); err == nil {
		ts = time.Unix(unixSec, 0).UTC()
	} else if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		ts = parsed.UTC()
	} else {
		return time.Time{}, ErrStaleWebhookTimestamp
	}
	diff := now.UTC().Sub(ts)
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance {
		return time.Time{}, ErrStaleWebhookTimestamp
	}
	return ts, nil
}
