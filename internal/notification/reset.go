package notification

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/rs/zerolog"
)

// EmailSender is the minimal email transport used by the password reset notifier.
type EmailSender interface {
	Send(ctx context.Context, to, subject, body string) error
}

// ResetEmailNotifier turns a password-reset token into a one-time recovery link
// and hands it to the configured email transport.
type ResetEmailNotifier struct {
	sender   EmailSender
	resetURL string
}

// NewResetEmailNotifier validates the recovery URL and returns a notifier.
func NewResetEmailNotifier(sender EmailSender, resetURL string) (*ResetEmailNotifier, error) {
	u, err := url.Parse(strings.TrimSpace(resetURL))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("password reset URL must be an absolute http(s) URL")
	}
	if sender == nil {
		return nil, fmt.Errorf("email sender is required")
	}
	return &ResetEmailNotifier{sender: sender, resetURL: u.String()}, nil
}

// NotifyPasswordReset sends the recovery link. The token is never logged by
// this production notifier.
func (n *ResetEmailNotifier) NotifyPasswordReset(ctx context.Context, to, token string) error {
	link, err := ResetLink(n.resetURL, token)
	if err != nil {
		return err
	}
	body := "Halo,\n\n" +
		"Kami menerima permintaan untuk mengatur ulang kata sandi akun Nusantara Finance Anda.\n" +
		"Buka tautan berikut dalam 20 menit untuk membuat kata sandi baru:\n\n" +
		link + "\n\n" +
		"Jika Anda tidak meminta reset kata sandi, abaikan email ini. Kata sandi lama Anda tetap berlaku.\n" +
		"Jangan bagikan tautan ini kepada siapa pun.\n\n" +
		"Nusantara Finance Security"
	return n.sender.Send(ctx, to, "Reset Kata Sandi Nusantara Finance", body)
}

// ResetLink appends the token as a query parameter without altering existing parameters.
func ResetLink(base, token string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid password reset URL")
	}
	q := u.Query()
	q.Set("token", token)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// LogResetNotifier is a development/test-only notifier that writes the
// recovery link to the application log. It must never be enabled in production.
type LogResetNotifier struct {
	log      zerolog.Logger
	resetURL string
}

// NewLogResetNotifier returns a development notifier.
func NewLogResetNotifier(log zerolog.Logger, resetURL string) (*LogResetNotifier, error) {
	if _, err := ResetLink(resetURL, "probe"); err != nil {
		return nil, fmt.Errorf("password reset URL must be an absolute http(s) URL")
	}
	return &LogResetNotifier{log: log, resetURL: resetURL}, nil
}

// NotifyPasswordReset logs the recovery link for local development.
func (n *LogResetNotifier) NotifyPasswordReset(_ context.Context, to, token string) error {
	link, err := ResetLink(n.resetURL, token)
	if err != nil {
		return err
	}
	n.log.Warn().Str("recipient", to).Str("delivery", "log-dev-only").Msg("password reset link issued (development log adapter): " + link)
	return nil
}
