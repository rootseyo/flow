// Package accounts runs BrightFlow's own accounts: email
// sign-up with verification links, password reset, Google sign-in, account
// settings and account deletion. Every new account gets its own workspace.
package accounts

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	// PublicURL is the https origin users open, used in emailed links and the Google callback.
	PublicURL string
	// Policies shown and accepted at sign-up. Sign-up stays closed until all four are set.
	TermsURL, PrivacyURL, TermsVersion, PrivacyVersion string
	Timezone                                           string // time zone of new workspaces
	Google                                             *GoogleConfig
	Mail                                               *SMTPConfig
}

type GoogleConfig struct {
	ClientID, ClientSecret string
	// Endpoints; tests replace them. Defaults are Google's published OAuth endpoints.
	AuthURL, TokenURL string
}

// FromEnvironment reads account settings. BRIGHTFLOW_PUBLIC_URL defaults to
// http://localhost:8080 for development.
func FromEnvironment() (*Config, error) {
	cfg := Config{
		PublicURL: strings.TrimSuffix(envOr("BRIGHTFLOW_PUBLIC_URL", "http://localhost:8080"), "/"),
		TermsURL:  os.Getenv("BRIGHTFLOW_TERMS_URL"), PrivacyURL: os.Getenv("BRIGHTFLOW_PRIVACY_URL"),
		TermsVersion: os.Getenv("BRIGHTFLOW_TERMS_VERSION"), PrivacyVersion: os.Getenv("BRIGHTFLOW_PRIVACY_VERSION"),
		Timezone: os.Getenv("BRIGHTFLOW_DEFAULT_TIMEZONE"),
	}
	if cfg.Timezone == "" {
		cfg.Timezone = "Asia/Seoul"
	}
	if id := os.Getenv("BRIGHTFLOW_GOOGLE_CLIENT_ID"); id != "" {
		secret, err := secretFile("BRIGHTFLOW_GOOGLE_CLIENT_SECRET_FILE")
		if err != nil {
			return nil, err
		}
		cfg.Google = &GoogleConfig{ClientID: id, ClientSecret: secret}
	}
	if host := os.Getenv("BRIGHTFLOW_SMTP_HOST"); host != "" {
		port, err := strconv.Atoi(envOr("BRIGHTFLOW_SMTP_PORT", "587"))
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("invalid BRIGHTFLOW_SMTP_PORT")
		}
		mail := &SMTPConfig{Host: host, Port: port, Username: os.Getenv("BRIGHTFLOW_SMTP_USERNAME"), From: os.Getenv("BRIGHTFLOW_MAIL_FROM")}
		if path := os.Getenv("BRIGHTFLOW_SMTP_PASSWORD_FILE"); path != "" {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, errors.New("cannot read BRIGHTFLOW_SMTP_PASSWORD_FILE")
			}
			mail.Password = strings.TrimSpace(string(data)) // empty: the relay needs no password
		}
		if mail.Password != "" && mail.Username == "" {
			return nil, errors.New("BRIGHTFLOW_SMTP_PASSWORD_FILE requires BRIGHTFLOW_SMTP_USERNAME")
		}
		cfg.Mail = mail
	}
	return &cfg, cfg.Validate()
}

func (c *Config) Validate() error {
	u, err := url.Parse(c.PublicURL)
	if err != nil || !secureOrigin(u) || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return errors.New("BRIGHTFLOW_PUBLIC_URL must be an https origin")
	}
	policies := []string{c.TermsURL, c.PrivacyURL, c.TermsVersion, c.PrivacyVersion}
	set := 0
	for _, p := range policies {
		if p != "" {
			set++
		}
	}
	if set != 0 && set != len(policies) {
		return errors.New("set all of BRIGHTFLOW_TERMS_URL, BRIGHTFLOW_PRIVACY_URL, BRIGHTFLOW_TERMS_VERSION and BRIGHTFLOW_PRIVACY_VERSION, or none")
	}
	for _, link := range []string{c.TermsURL, c.PrivacyURL} {
		if link == "" {
			continue
		}
		if u, err := url.Parse(link); err != nil || !secureOrigin(u) || u.User != nil {
			return errors.New("policy URLs must be https")
		}
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil || c.Timezone == "Local" {
		return errors.New("BRIGHTFLOW_DEFAULT_TIMEZONE must be an IANA time zone")
	}
	if g := c.Google; g != nil {
		if g.ClientSecret == "" {
			return errors.New("BRIGHTFLOW_GOOGLE_CLIENT_SECRET_FILE is required with BRIGHTFLOW_GOOGLE_CLIENT_ID")
		}
		if g.AuthURL == "" {
			g.AuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
		}
		if g.TokenURL == "" {
			g.TokenURL = "https://oauth2.googleapis.com/token"
		}
	}
	if m := c.Mail; m != nil {
		if _, err := parseAddress(m.From); err != nil {
			return errors.New("BRIGHTFLOW_MAIL_FROM must be an email address")
		}
	}
	return nil
}

// SignupOpen reports whether new accounts can be created: the policies are
// published and either email delivery or Google sign-in is available.
func (c *Config) SignupOpen() bool {
	return c.TermsVersion != "" && (c.Mail != nil || c.Google != nil)
}

// secureOrigin permits https, and http only for loopback hosts (development and tests).
func secureOrigin(u *url.URL) bool {
	switch u.Scheme {
	case "https":
		return u.Host != ""
	case "http":
		host := u.Hostname()
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	return false
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func secretFile(key string) (string, error) {
	path := os.Getenv(key)
	if path == "" {
		return "", errors.New(key + " is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("cannot read " + key)
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", errors.New(key + " is empty")
	}
	return value, nil
}
