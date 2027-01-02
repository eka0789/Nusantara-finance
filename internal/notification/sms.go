package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SMSConfig describes an operator-supplied HTTP SMS gateway. The API key is
// sent in the X-API-Key header; the gateway contract is POST JSON
// {"to":"+62...","sender":"...","message":"..."} with a 2xx response.
type SMSConfig struct {
	GatewayURL string
	APIKey     string
	SenderID   string
	Timeout    time.Duration
}

// WebhookSMS delivers SMS messages through the configured HTTP gateway.
type WebhookSMS struct {
	endpoint *url.URL
	apiKey   string
	senderID string
	client   *http.Client
}

// NewWebhookSMS validates the gateway URL and returns an SMS sender.
func NewWebhookSMS(cfg SMSConfig) (*WebhookSMS, error) {
	raw := strings.TrimSpace(cfg.GatewayURL)
	if raw == "" {
		return nil, errors.New("sms gateway URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("sms gateway URL must be http(s)")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &WebhookSMS{
		endpoint: u,
		apiKey:   cfg.APIKey,
		senderID: strings.TrimSpace(cfg.SenderID),
		client: &http.Client{
			Timeout: timeout,
			// Never follow redirects: the API key must only be sent to the
			// operator-configured gateway endpoint, never to a redirect target.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

type smsPayload struct {
	To      string `json:"to"`
	Sender  string `json:"sender,omitempty"`
	Message string `json:"message"`
}

// Send delivers one SMS. Recipients must be in E.164 format.
func (s *WebhookSMS) Send(ctx context.Context, to, message string) error {
	to = strings.TrimSpace(to)
	if len(to) < 8 || len(to) > 16 || !strings.HasPrefix(to, "+") {
		return errors.New("sms recipient must be in E.164 format")
	}
	for _, r := range to[1:] {
		if r < '0' || r > '9' {
			return errors.New("sms recipient must be in E.164 format")
		}
	}
	if strings.TrimSpace(message) == "" {
		return errors.New("sms message must not be empty")
	}
	body, err := json.Marshal(smsPayload{To: to, Sender: s.senderID, Message: message})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.apiKey != "" {
		req.Header.Set("X-API-Key", s.apiKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("sms gateway request: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("sms gateway returned HTTP %d", resp.StatusCode)
	}
	return nil
}
