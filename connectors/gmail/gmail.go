// Package gmail is the Gmail connector. It sends mail as the Google account
// that authorized the connection, using only the gmail.send scope (Google
// classifies it as sensitive, not restricted). It cannot read mail.
package gmail

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/BrightNetworks-kr/B-Flow/connectors/internal/rest"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

const (
	Type      = "gmail"
	AuthURL   = "https://accounts.google.com/o/oauth2/v2/auth"
	TokenURL  = "https://oauth2.googleapis.com/token"
	SendScope = "https://www.googleapis.com/auth/gmail.send"
	// Scopes requested when a connection is authorized. openid and email
	// identify the account in the connection list.
	Scopes  = "openid email " + SendScope
	sendURL = "https://gmail.googleapis.com/gmail/v1/users/me/messages/send"

	MaxRecipients = 20
)

func Descriptor() connector.Descriptor {
	return connector.Descriptor{
		Type: Type,
		Name: "Gmail",
		AuthMethods: []connector.AuthMethod{
			{Type: "oauth_authorization_code", Support: connector.PendingVerification, Note: "Google OAuth 2.0 with the gmail.send scope. Until Google verifies the app, users see an unverified-app warning and the number of users is limited."},
		},
		Capabilities: []connector.Capability{connector.CapAuthentication, connector.CapWriteActions},
		EventTypes:   []connector.EventType{},
	}
}

type Client struct{ http *http.Client }

func New(client *http.Client) *Client { return &Client{http: client} }

// Message is a plain-text message.
type Message struct {
	To      []string
	Subject string
	Body    string
}

// Validate rejects anything that could inject headers or exceed limits.
func (m Message) Validate() error {
	if len(m.To) == 0 || len(m.To) > MaxRecipients {
		return rest.InputError("invalid_recipients")
	}
	for _, to := range m.To {
		addr, err := mail.ParseAddress(to)
		if err != nil || addr.Address != to || len(to) > 254 || strings.ContainsAny(to, "\r\n,;") {
			return rest.InputError("invalid_recipients")
		}
	}
	if strings.TrimSpace(m.Subject) == "" || len(m.Subject) > 400 || strings.IndexFunc(m.Subject, unicode.IsControl) >= 0 {
		return rest.InputError("invalid_subject")
	}
	if len(m.Body) > 100<<10 {
		return rest.InputError("body_too_long")
	}
	return nil
}

// Raw builds the RFC 5322 message. The sender is the authorized account, set by Gmail.
func (m Message) Raw(key string) []byte {
	var b strings.Builder
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("To", strings.Join(m.To, ", "))
	header("Subject", mime.BEncoding.Encode("UTF-8", m.Subject))
	header("Date", time.Now().UTC().Format(time.RFC1123Z))
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	header("Message-ID", "<"+base64.RawURLEncoding.EncodeToString(id)+"@brightflow>")
	if key != "" {
		header("X-BrightFlow-Action", key)
	}
	header("MIME-Version", "1.0")
	header("Content-Type", `text/plain; charset="UTF-8"`)
	header("Content-Transfer-Encoding", "base64")
	b.WriteString("\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(m.Body))
	for len(encoded) > 76 {
		b.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded + "\r\n")
	return []byte(b.String())
}

// Send sends the message and returns Gmail's message ID. key identifies the
// workflow action in a header, so a recipient can trace the message.
func (c *Client) Send(ctx context.Context, auth connector.AuthProvider, m Message, key string) (string, error) {
	if err := m.Validate(); err != nil {
		return "", err
	}
	data, err := rest.Call(ctx, c.http, auth, http.MethodPost, sendURL,
		map[string]string{"raw": base64.RawURLEncoding.EncodeToString(m.Raw(key))}, true)
	if err != nil {
		return "", err
	}
	var sent struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &sent)
	return sent.ID, nil
}

// GrantedSend reports whether a token response's scope includes gmail.send.
// Google lets users untick individual scopes on the consent screen.
func GrantedSend(scope string) bool {
	for _, s := range strings.Fields(scope) {
		if s == SendScope {
			return true
		}
	}
	return false
}

// Account reads the verified email address from an ID token returned by
// Google's token endpoint over TLS (OpenID Connect Core 3.1.3.7 allows
// skipping the signature check for tokens received directly from the token endpoint).
func Account(idToken, clientID string) string {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Iss           string `json:"iss"`
		Aud           string `json:"aud"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Aud != clientID || !claims.EmailVerified ||
		(claims.Iss != "https://accounts.google.com" && claims.Iss != "accounts.google.com") || len(claims.Email) > 254 {
		return ""
	}
	return claims.Email
}
