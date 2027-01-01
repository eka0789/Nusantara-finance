// Package notification delivers transactional messages to customers through
// pluggable adapters. Production uses explicit SMTP/SMS gateway configuration;
// sandbox adapters never fabricate delivery and are limited to non-production.
package notification

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// EmailConfig describes the outbound SMTP relay.
type EmailConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	// TLSMode is one of "starttls" (default, typically port 587), "tls"
	// (implicit TLS, typically port 465), or "none" (local test relays only).
	TLSMode string
}

// SMTPSender delivers plain-text email through an operator-supplied SMTP relay.
type SMTPSender struct {
	cfg     EmailConfig
	timeout time.Duration
}

// NewSMTPSender validates the relay configuration and returns a sender.
func NewSMTPSender(cfg EmailConfig, timeout time.Duration) (*SMTPSender, error) {
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.Username = strings.TrimSpace(cfg.Username)
	cfg.From = strings.TrimSpace(cfg.From)
	cfg.TLSMode = strings.ToLower(strings.TrimSpace(cfg.TLSMode))
	if cfg.TLSMode == "" {
		cfg.TLSMode = "starttls"
	}
	if cfg.Host == "" {
		return nil, errors.New("smtp host is required")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, errors.New("smtp port must be between 1 and 65535")
	}
	if _, err := mail.ParseAddress(cfg.From); err != nil {
		return nil, errors.New("smtp from address is invalid")
	}
	switch cfg.TLSMode {
	case "starttls", "tls", "none":
	default:
		return nil, errors.New("smtp tls mode must be starttls, tls, or none")
	}
	if cfg.Password != "" && cfg.Username == "" {
		return nil, errors.New("smtp username is required when a password is set")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &SMTPSender{cfg: cfg, timeout: timeout}, nil
}

// Send delivers one plain-text message. Header values are derived from
// validated addresses and a constant subject to prevent header injection.
func (s *SMTPSender) Send(ctx context.Context, to, subject, body string) error {
	toAddr, err := mail.ParseAddress(strings.TrimSpace(to))
	if err != nil {
		return errors.New("recipient address is invalid")
	}
	fromAddr, err := mail.ParseAddress(s.cfg.From)
	if err != nil {
		return errors.New("sender address is invalid")
	}
	subject = sanitizeHeader(subject)
	msg := buildMessage(fromAddr.Address, toAddr.Address, subject, body)

	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	dialer := &net.Dialer{Timeout: s.timeout}
	deadline, _ := ctx.Deadline()
	if deadline.IsZero() {
		deadline = time.Now().Add(s.timeout)
	}

	var conn net.Conn
	tlsConfig := &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
	if s.cfg.TLSMode == "tls" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsConfig)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp deadline: %w", err)
	}

	client, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer client.Close()

	if s.cfg.TLSMode == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("smtp server does not offer STARTTLS")
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}
	if s.cfg.Username != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return errors.New("smtp server does not offer AUTH")
		}
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := client.Mail(fromAddr.Address); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err := client.Rcpt(toAddr.Address); err != nil {
		return fmt.Errorf("smtp RCPT TO: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp commit: %w", err)
	}
	// DATA was already committed by w.Close(); a failed QUIT must not cause the
	// notifier to retry and send a duplicate recovery email.
	_ = client.Quit()
	return nil
}

func sanitizeHeader(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

func buildMessage(from, to, subject, body string) []byte {
	// RFC 5322 with CRLF line endings; body is plain text UTF-8.
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\n", "\r\n")
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	b.WriteString(normalized)
	return []byte(b.String())
}
