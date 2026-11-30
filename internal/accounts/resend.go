package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ResendConfig sends account email through the Resend HTTP API
// (https://resend.com/docs/api-reference/emails/send-email).
type ResendConfig struct {
	APIKey string
	From   string
	// Endpoint defaults to Resend's send endpoint; tests replace it.
	Endpoint string
}

const resendEndpoint = "https://api.resend.com/emails"

type resendMailer struct {
	cfg    ResendConfig
	client *http.Client
}

// NewResendMailer returns a Mailer that posts to the Resend API. Outbound
// requests honour HTTPS_PROXY like the rest of the application.
func NewResendMailer(cfg ResendConfig) Mailer {
	if cfg.Endpoint == "" {
		cfg.Endpoint = resendEndpoint
	}
	return resendMailer{cfg: cfg, client: &http.Client{Timeout: 15 * time.Second}}
}

func (m resendMailer) Send(ctx context.Context, to, subject, body string) error {
	from, err := parseAddress(m.cfg.From)
	if err != nil {
		return err
	}
	recipient, err := parseAddress(to)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"from": from.String(), "to": []string{recipient.Address}, "subject": subject, "text": body,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.cfg.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "BrightFlow")
	res, err := m.client.Do(req)
	if err != nil {
		// The error names the endpoint, never the key or the message.
		return fmt.Errorf("resend request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		return nil
	}
	// Report only Resend's error name (for example "validation_error" or
	// "rate_limit_exceeded"); its message can repeat the recipient address.
	var failure struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&failure)
	return fmt.Errorf("resend: status %d %s", res.StatusCode, failure.Name)
}
