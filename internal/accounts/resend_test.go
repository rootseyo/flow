package accounts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResendMailer(t *testing.T) {
	const key = "re_test_secret_key"
	var got struct {
		From    string   `json:"from"`
		To      []string `json:"to"`
		Subject string   `json:"subject"`
		Text    string   `json:"text"`
	}
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %v", r.Method, r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			w.Write([]byte(`{"id":"49a3999c-0ce1-4ea6-ab68-afcd6dc2e794"}`))
		} else {
			w.Write([]byte(`{"statusCode":422,"name":"validation_error","message":"Invalid to field: bob@example.test"}`))
		}
	}))
	defer srv.Close()
	m := NewResendMailer(ResendConfig{APIKey: key, From: "BrightFlow <noreply@example.test>", Endpoint: srv.URL})
	ctx := context.Background()

	if err := m.Send(ctx, "bob@example.test", "BrightFlow 비밀번호 재설정 / Reset", "link\n"); err != nil {
		t.Fatal(err)
	}
	if got.From != `"BrightFlow" <noreply@example.test>` || len(got.To) != 1 || got.To[0] != "bob@example.test" ||
		got.Subject != "BrightFlow 비밀번호 재설정 / Reset" || got.Text != "link\n" {
		t.Fatalf("payload %+v", got)
	}

	status = http.StatusUnprocessableEntity
	err := m.Send(ctx, "bob@example.test", "s", "b")
	if err == nil || !strings.Contains(err.Error(), "422 validation_error") {
		t.Fatalf("error %v", err)
	}
	// Errors carry neither the key nor Resend's message, which repeats the address.
	if strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "bob@") {
		t.Fatalf("error leaks details: %v", err)
	}
	// Header injection through the recipient is refused before any request.
	if err := m.Send(ctx, "bob@example.test\r\nBcc: eve@example.test", "s", "b"); err == nil {
		t.Fatal("address with a line break accepted")
	}
}

func TestResendConfiguration(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "resend")
	os.WriteFile(keyFile, []byte("re_from_file\n"), 0o600)
	t.Setenv("BRIGHTFLOW_PUBLIC_URL", "https://app.example.test")
	t.Setenv("BRIGHTFLOW_MAIL_PROVIDER", "resend")
	t.Setenv("BRIGHTFLOW_RESEND_API_KEY_FILE", keyFile)
	t.Setenv("BRIGHTFLOW_MAIL_FROM", "BrightFlow <noreply@example.test>")
	cfg, err := FromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Resend == nil || cfg.Resend.APIKey != "re_from_file" || cfg.Mail != nil {
		t.Fatalf("config %+v", cfg)
	}
	if _, ok := cfg.Mailer().(resendMailer); !ok {
		t.Fatalf("mailer %T", cfg.Mailer())
	}

	for name, set := range map[string]func(){
		"empty key":      func() { os.WriteFile(keyFile, nil, 0o600) },
		"no sender":      func() { t.Setenv("BRIGHTFLOW_MAIL_FROM", "") },
		"with smtp":      func() { t.Setenv("BRIGHTFLOW_SMTP_HOST", "smtp.example.test") },
		"unknown option": func() { t.Setenv("BRIGHTFLOW_MAIL_PROVIDER", "carrier-pigeon") },
	} {
		t.Run(name, func(t *testing.T) {
			os.WriteFile(keyFile, []byte("re_from_file"), 0o600)
			t.Setenv("BRIGHTFLOW_MAIL_PROVIDER", "resend")
			t.Setenv("BRIGHTFLOW_MAIL_FROM", "BrightFlow <noreply@example.test>")
			t.Setenv("BRIGHTFLOW_SMTP_HOST", "")
			set()
			if _, err := FromEnvironment(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
