// Package sso signs users in with Bright SSO, the Bright Networks account
// service (an authorization-code + PKCE protocol, not OIDC). The code exchange
// and profile lookup run on the server. A new subject gets its own user and
// workspace; the unverified email is never used to find or merge accounts.
package sso

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Provider is the user_identities.provider value for Bright SSO subjects.
const Provider = "bright-sso"

// Error codes returned to the browser as /?sso_error=<code>.
var (
	ErrFailed     = errors.New("sso_failed")
	ErrDenied     = errors.New("access_denied")
	ErrConsent    = errors.New("consent_outdated")
	ErrDisabled   = errors.New("account_disabled")
	ErrSuspended  = errors.New("workspace_suspended")
	ErrBadRequest = errors.New("sso_invalid_request")
)

type Config struct {
	Issuer         string // https origin of the SSO provider
	ClientID       string
	RedirectURI    string
	TermsVersion   string
	PrivacyVersion string
	Timezone       string // time zone of new workspaces
}

// FromEnvironment reads BRIGHTFLOW_SSO_*. It returns nil when SSO is not configured.
func FromEnvironment() (*Config, error) {
	cfg := Config{
		Issuer: os.Getenv("BRIGHTFLOW_SSO_ISSUER"), ClientID: os.Getenv("BRIGHTFLOW_SSO_CLIENT_ID"),
		RedirectURI: os.Getenv("BRIGHTFLOW_SSO_REDIRECT_URI"), TermsVersion: os.Getenv("BRIGHTFLOW_SSO_TERMS_VERSION"),
		PrivacyVersion: os.Getenv("BRIGHTFLOW_SSO_PRIVACY_VERSION"), Timezone: os.Getenv("BRIGHTFLOW_DEFAULT_TIMEZONE"),
	}
	if cfg.Issuer == "" && cfg.ClientID == "" && cfg.RedirectURI == "" {
		return nil, nil
	}
	if cfg.Timezone == "" {
		cfg.Timezone = "Asia/Seoul"
	}
	return &cfg, cfg.Validate()
}

func (c Config) Validate() error {
	issuer, err := url.Parse(c.Issuer)
	if err != nil || !allowedOrigin(issuer) || issuer.Path != "" && issuer.Path != "/" || issuer.RawQuery != "" || issuer.User != nil {
		return errors.New("BRIGHTFLOW_SSO_ISSUER must be an https origin")
	}
	redirect, err := url.Parse(c.RedirectURI)
	if err != nil || !allowedOrigin(redirect) || redirect.RawQuery != "" || redirect.Fragment != "" || redirect.User != nil {
		return errors.New("BRIGHTFLOW_SSO_REDIRECT_URI must be an https URL without query")
	}
	if c.ClientID == "" || c.TermsVersion == "" || c.PrivacyVersion == "" {
		return errors.New("BRIGHTFLOW_SSO_CLIENT_ID, BRIGHTFLOW_SSO_TERMS_VERSION and BRIGHTFLOW_SSO_PRIVACY_VERSION are required")
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil || c.Timezone == "Local" {
		return errors.New("BRIGHTFLOW_DEFAULT_TIMEZONE must be an IANA time zone")
	}
	return nil
}

// allowedOrigin permits https, and http only for loopback hosts (development and tests).
func allowedOrigin(u *url.URL) bool {
	switch u.Scheme {
	case "https":
		return u.Host != ""
	case "http":
		host := u.Hostname()
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	return false
}

func (c Config) issuer() string { return strings.TrimSuffix(c.Issuer, "/") }

type Service struct {
	cfg    Config
	pool   *pgxpool.Pool
	store  *auth.Store
	client *http.Client
}

func New(cfg Config, pool *pgxpool.Pool, store *auth.Store, client *http.Client) *Service {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	// Never follow redirects from the token or profile endpoints.
	copy := *client
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Service{cfg: cfg, pool: pool, store: store, client: &copy}
}

const pendingLifetime = 10 * time.Minute

func random() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func digest(value string) []byte { sum := sha256.Sum256([]byte(value)); return sum[:] }

// Begin stores a pending login and returns the authorize URL and the browser
// binding nonce (to be set as an HttpOnly cookie).
func (s *Service) Begin(ctx context.Context) (string, string, error) {
	state, verifier, binding := random(), random(), random()
	q := dbsql.New(s.pool)
	_ = q.CleanPendingLogins(ctx)
	if err := q.CreatePendingLogin(ctx, dbsql.CreatePendingLoginParams{
		StateHash: digest(state), BindingHash: digest(binding), Verifier: verifier, ExpiresAt: ts(time.Now().Add(pendingLifetime)),
	}); err != nil {
		return "", "", err
	}
	challenge := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"response_type": {"code"}, "client_id": {s.cfg.ClientID}, "redirect_uri": {s.cfg.RedirectURI},
		"state": {state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"}, "scope": {"profile"},
	}
	return s.cfg.issuer() + "/api/sso/authorize?" + query.Encode(), binding, nil
}

// Profile is the Bright SSO userinfo response.
type Profile struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Audience string `json:"aud"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Consent  struct {
		TermsVersion   string `json:"terms_version"`
		PrivacyVersion string `json:"privacy_version"`
	} `json:"consent"`
}

var subjectPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,200}$`)

// Complete validates the callback, exchanges the code and returns a session token.
// The pending login is consumed even when a later step fails.
func (s *Service) Complete(ctx context.Context, query url.Values, binding string) (string, error) {
	state := query.Get("state")
	if state == "" || binding == "" {
		return "", ErrBadRequest
	}
	pending, err := dbsql.New(s.pool).ConsumePendingLogin(ctx, digest(state))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrBadRequest
	}
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare(pending.BindingHash, digest(binding)) != 1 || query.Get("iss") != s.cfg.issuer() {
		return "", ErrBadRequest
	}
	if query.Get("error") == "access_denied" {
		return "", ErrDenied
	}
	code := query.Get("code")
	if code == "" || query.Get("error") != "" {
		return "", ErrFailed
	}
	token, err := s.exchange(ctx, code, pending.Verifier)
	if err != nil {
		return "", err
	}
	profile, err := s.profile(ctx, token)
	if err != nil {
		return "", err
	}
	return s.signIn(ctx, profile)
}

func (s *Service) exchange(ctx context.Context, code, verifier string) (string, error) {
	form := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {s.cfg.ClientID}, "code": {code},
		"redirect_uri": {s.cfg.RedirectURI}, "code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.issuer()+"/api/sso/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var body struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := s.call(req, &body); err != nil {
		return "", err
	}
	if body.AccessToken == "" || !strings.EqualFold(body.TokenType, "Bearer") {
		return "", fmt.Errorf("%w: unexpected token response", ErrFailed)
	}
	return body.AccessToken, nil
}

func (s *Service) profile(ctx context.Context, token string) (Profile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.issuer()+"/api/sso/userinfo", nil)
	if err != nil {
		return Profile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-SSO-Client-ID", s.cfg.ClientID)
	var p Profile
	if err := s.call(req, &p); err != nil {
		return Profile{}, err
	}
	if p.Issuer != s.cfg.issuer() || p.Audience != s.cfg.ClientID || !subjectPattern.MatchString(p.Subject) {
		return Profile{}, fmt.Errorf("%w: profile issuer, audience or subject mismatch", ErrFailed)
	}
	if p.Consent.TermsVersion != s.cfg.TermsVersion || p.Consent.PrivacyVersion != s.cfg.PrivacyVersion {
		return Profile{}, ErrConsent
	}
	return p, nil
}

func (s *Service) call(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrFailed, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrFailed, err)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %s returned %d", ErrFailed, req.URL.Path, res.StatusCode)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: %v", ErrFailed, err)
	}
	return nil
}

// signIn maps the subject to a user, creating the user and a workspace on first sign-in.
func (s *Service) signIn(ctx context.Context, p Profile) (string, error) {
	email := strings.ToLower(strings.TrimSpace(p.Email))
	if len(email) > 254 || !strings.Contains(email, "@") {
		email = ""
	}
	name := strings.TrimSpace(p.Name)
	if utf8.RuneCountInString(name) > 80 {
		name = string([]rune(name)[:80])
	}
	var token string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		user, workspace, err := s.resolve(ctx, q, p.Subject, email, name)
		if err != nil {
			return err
		}
		token, err = s.store.StartSession(ctx, q, user, workspace)
		return err
	})
	return token, err
}

func (s *Service) resolve(ctx context.Context, q *dbsql.Queries, subject, email, name string) (string, string, error) {
	identity, err := q.FindIdentity(ctx, dbsql.FindIdentityParams{Provider: Provider, Subject: subject})
	if err == nil {
		if identity.Disabled {
			return "", "", ErrDisabled
		}
		// Keep the display email and name current; they are informational only.
		if email != "" {
			if err := q.UpdateUserProfile(ctx, dbsql.UpdateUserProfileParams{ID: identity.ID, Email: email, Name: name}); err != nil {
				return "", "", err
			}
		}
		member, err := q.FindMembership(ctx, identity.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", ErrDisabled // an operator removed every membership
		}
		if err != nil {
			return "", "", err
		}
		if member.Suspended {
			return "", "", ErrSuspended
		}
		return identity.ID, member.WorkspaceID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", "", err
	}
	if email == "" {
		return "", "", fmt.Errorf("%w: profile has no email", ErrFailed)
	}
	user, err := q.CreateSSOUser(ctx, dbsql.CreateSSOUserParams{Email: email, Name: name})
	if err != nil {
		return "", "", err
	}
	// A concurrent first sign-in for the same subject wins; this one retries.
	inserted, err := q.InsertIdentity(ctx, dbsql.InsertIdentityParams{Provider: Provider, Subject: subject, UserID: user})
	if err != nil {
		return "", "", err
	}
	if inserted == 0 {
		return "", "", fmt.Errorf("%w: concurrent sign-up", ErrFailed)
	}
	label := name
	if label == "" {
		label = strings.SplitN(email, "@", 2)[0]
	}
	workspace, err := q.CreateSignupWorkspace(ctx, dbsql.CreateSignupWorkspaceParams{Name: truncate(label+"'s workspace", 120), Timezone: s.cfg.Timezone})
	if err != nil {
		return "", "", err
	}
	if err := q.AddAdministrator(ctx, dbsql.AddAdministratorParams{WorkspaceID: workspace, UserID: user}); err != nil {
		return "", "", err
	}
	if err := q.AuditUser(ctx, dbsql.AuditUserParams{WorkspaceID: workspace, ActorID: auth.UUID(user), Action: "workspace.created_via_sso"}); err != nil {
		return "", "", err
	}
	return user, workspace, nil
}

func truncate(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return string([]rune(value)[:limit])
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
