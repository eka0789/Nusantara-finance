package notification

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type captureSender struct {
	to, subject, body string
	err               error
}

func (c *captureSender) Send(_ context.Context, to, subject, body string) error {
	c.to, c.subject, c.body = to, subject, body
	return c.err
}

func TestResetLinkPreservesExistingQuery(t *testing.T) {
	link, err := ResetLink("https://app.example.com/reset-password?locale=id", "abc+def/==")
	if err != nil {
		t.Fatalf("ResetLink: %v", err)
	}
	if !strings.HasPrefix(link, "https://app.example.com/reset-password?") || !strings.Contains(link, "locale=id") {
		t.Fatalf("existing query lost: %s", link)
	}
	if !strings.Contains(link, "token=abc%2Bdef%2F%3D%3D") {
		t.Fatalf("token not URL-escaped: %s", link)
	}
}

func TestResetEmailNotifierBuildsRecoveryMessage(t *testing.T) {
	capture := &captureSender{}
	notifier, err := NewResetEmailNotifier(capture, "https://app.example.com/reset-password")
	if err != nil {
		t.Fatalf("NewResetEmailNotifier: %v", err)
	}
	if err := notifier.NotifyPasswordReset(context.Background(), "siti@example.com", "raw-token-value"); err != nil {
		t.Fatalf("NotifyPasswordReset: %v", err)
	}
	if capture.to != "siti@example.com" {
		t.Fatalf("unexpected recipient: %q", capture.to)
	}
	if !strings.Contains(capture.body, "https://app.example.com/reset-password?token=raw-token-value") {
		t.Fatalf("recovery link missing from body: %s", capture.body)
	}
	if !strings.Contains(capture.body, "20 menit") {
		t.Fatalf("expiry guidance missing from body")
	}
	if _, err := NewResetEmailNotifier(nil, "https://app.example.com/reset"); err == nil {
		t.Fatalf("expected error for nil sender")
	}
	if _, err := NewResetEmailNotifier(capture, "not-a-url"); err == nil {
		t.Fatalf("expected error for invalid reset URL")
	}
}

func startFakeSMTP(t *testing.T) (addr string, received <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	out := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := bufio.NewWriter(conn)
		reply := func(s string) {
			_, _ = w.WriteString(s + "\r\n")
			_ = w.Flush()
		}
		reply("220 localhost ESMTP test")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				reply("250-localhost")
				reply("250 SIZE 102400")
			case strings.HasPrefix(cmd, "MAIL FROM:"):
				reply("250 OK")
			case strings.HasPrefix(cmd, "RCPT TO:"):
				reply("250 OK")
			case cmd == "DATA":
				reply("354 End data with <CR><LF>.<CR><LF>")
				var sb strings.Builder
				for {
					dl, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if strings.TrimRight(dl, "\r\n") == "." {
						break
					}
					sb.WriteString(dl)
				}
				out <- sb.String()
				reply("250 Queued")
			case cmd == "QUIT":
				reply("221 Bye")
				return
			default:
				reply("250 OK")
			}
		}
	}()
	return ln.Addr().String(), out
}

func TestSMTPSenderDeliversPlainTextMessage(t *testing.T) {
	addr, received := startFakeSMTP(t)
	host, portStr, _ := net.SplitHostPort(addr)
	port := 0
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	sender, err := NewSMTPSender(EmailConfig{Host: host, Port: port, From: "Nusantara Finance <no-reply@example.com>", TLSMode: "none"}, 5*time.Second)
	if err != nil {
		t.Fatalf("NewSMTPSender: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sender.Send(ctx, "siti@example.com", "Reset Kata Sandi", "Buka tautan berikut.\nBaris kedua."); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case msg := <-received:
		for _, want := range []string{"From: no-reply@example.com", "To: siti@example.com", "Subject: Reset Kata Sandi", "Content-Type: text/plain; charset=UTF-8", "Buka tautan berikut.\r\nBaris kedua."} {
			if !strings.Contains(msg, want) {
				t.Fatalf("message missing %q:\n%s", want, msg)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("SMTP relay did not receive DATA")
	}
	if err := sender.Send(ctx, "not-an-email", "x", "y"); err == nil {
		t.Fatalf("expected invalid recipient error")
	}
}

func TestSMTPSenderRequiresSTARTTLSWhenConfigured(t *testing.T) {
	addr, _ := startFakeSMTP(t)
	host, portStr, _ := net.SplitHostPort(addr)
	port := 0
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	sender, err := NewSMTPSender(EmailConfig{Host: host, Port: port, From: "no-reply@example.com", TLSMode: "starttls"}, 3*time.Second)
	if err != nil {
		t.Fatalf("NewSMTPSender: %v", err)
	}
	err = sender.Send(context.Background(), "siti@example.com", "subject", "body")
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected STARTTLS refusal, got %v", err)
	}
}

func TestSMTPSenderRejectsBadConfiguration(t *testing.T) {
	cases := []EmailConfig{
		{Port: 587, From: "a@example.com"},
		{Host: "smtp.example.com", Port: 0, From: "a@example.com"},
		{Host: "smtp.example.com", Port: 587, From: "invalid"},
		{Host: "smtp.example.com", Port: 587, From: "a@example.com", TLSMode: "bogus"},
		{Host: "smtp.example.com", Port: 587, From: "a@example.com", Password: "secret"},
	}
	for i, cfg := range cases {
		if _, err := NewSMTPSender(cfg, time.Second); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}
}

func TestWebhookSMSDeliversConfiguredPayload(t *testing.T) {
	var got map[string]string
	var apiKey, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, apiKey = r.Method, r.Header.Get("X-API-Key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	sender, err := NewWebhookSMS(SMSConfig{GatewayURL: srv.URL, APIKey: "test-key", SenderID: "NUSANTARA", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("NewWebhookSMS: %v", err)
	}
	if err := sender.Send(context.Background(), "+628123456789", "Kode Anda 123456"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if method != http.MethodPost || apiKey != "test-key" || got["to"] != "+628123456789" || got["sender"] != "NUSANTARA" || got["message"] != "Kode Anda 123456" {
		t.Fatalf("unexpected gateway request: method=%s key=%s payload=%v", method, apiKey, got)
	}
	if err := sender.Send(context.Background(), "08123456789", "x"); err == nil {
		t.Fatalf("expected E.164 validation error")
	}
	if err := sender.Send(context.Background(), "+628123456789", ""); err == nil {
		t.Fatalf("expected empty message error")
	}
}

func TestWebhookSMSReportsGatewayFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer srv.Close()
	sender, err := NewWebhookSMS(SMSConfig{GatewayURL: srv.URL})
	if err != nil {
		t.Fatalf("NewWebhookSMS: %v", err)
	}
	if err := sender.Send(context.Background(), "+628123456789", "hello"); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("expected HTTP 502 error, got %v", err)
	}
	if _, err := NewWebhookSMS(SMSConfig{GatewayURL: "ftp://sms.example.com"}); err == nil {
		t.Fatalf("expected invalid gateway URL error")
	}
}
