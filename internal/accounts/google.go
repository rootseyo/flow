package accounts

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// GoogleProvider is the user_identities.provider value for Google subjects.
const GoogleProvider = "google"

const pendingLifetime = 10 * time.Minute

func (s *Service) GoogleCallback() string { return s.cfg.PublicURL + "/api/auth/google/callback" }

// BeginGoogle stores a pending sign-in and returns Google's authorization URL
// and the browser binding nonce (set as an HttpOnly cookie). accepted records
// that the terms box was ticked; it is needed only to create a new account.
func (s *Service) BeginGoogle(ctx context.Context, accepted bool) (string, string, error) {
	g := s.cfg.Google
	if g == nil {
		return "", "", ErrFailed
	}
	state, verifier, nonce, binding := random(), random(), random(), random()
	q := dbsql.New(s.pool)
	_ = q.CleanPendingLogins(ctx)
	if err := q.CreatePendingLogin(ctx, dbsql.CreatePendingLoginParams{
		StateHash: digest(state), BindingHash: digest(binding), Verifier: verifier, Nonce: nonce,
		Accepted: accepted, ExpiresAt: ts(time.Now().Add(pendingLifetime)),
	}); err != nil {
		return "", "", err
	}
	challenge := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"client_id": {g.ClientID}, "redirect_uri": {s.GoogleCallback()}, "response_type": {"code"},
		"scope": {"openid email profile"}, "state": {state}, "nonce": {nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"},
		"prompt": {"select_account"},
	}
	return g.AuthURL + "?" + query.Encode(), binding, nil
}

// claims are the ID token fields BrightFlow relies on.
type claims struct {
	Issuer        string `json:"iss"`
	Audience      string `json:"aud"`
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Nonce         string `json:"nonce"`
	Expiry        int64  `json:"exp"`
}

// CompleteGoogle validates the callback, exchanges the code and returns a session token.
func (s *Service) CompleteGoogle(ctx context.Context, query url.Values, binding string) (string, error) {
	g := s.cfg.Google
	state := query.Get("state")
	if g == nil || state == "" || binding == "" {
		return "", ErrFailed
	}
	pending, err := dbsql.New(s.pool).ConsumePendingLogin(ctx, digest(state))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrFailed
	}
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare(pending.BindingHash, digest(binding)) != 1 {
		return "", ErrFailed
	}
	if query.Get("error") == "access_denied" {
		return "", ErrDenied
	}
	code := query.Get("code")
	if code == "" {
		return "", ErrFailed
	}
	c, err := s.exchange(ctx, code, pending.Verifier)
	if err != nil {
		return "", err
	}
	// The ID token comes straight from Google's token endpoint over TLS, so its
	// signature need not be checked (OpenID Connect Core 3.1.3.7); the claims are.
	if (c.Issuer != "https://accounts.google.com" && c.Issuer != "accounts.google.com") || c.Audience != g.ClientID ||
		time.Unix(c.Expiry, 0).Before(time.Now()) || c.Subject == "" || len(c.Subject) > 255 ||
		subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(pending.Nonce)) != 1 {
		return "", fmt.Errorf("%w: invalid ID token claims", ErrFailed)
	}
	if !c.EmailVerified || NormalizeEmail(c.Email) == "" {
		return "", fmt.Errorf("%w: Google account has no verified email", ErrFailed)
	}
	return s.signInGoogle(ctx, c, pending.Accepted)
}

func (s *Service) exchange(ctx context.Context, code, verifier string) (claims, error) {
	g := s.cfg.Google
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.GoogleCallback()},
		"client_id": {g.ClientID}, "client_secret": {g.ClientSecret}, "code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return claims{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return claims{}, fmt.Errorf("%w: token request: %v", ErrFailed, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil || res.StatusCode != http.StatusOK {
		return claims{}, fmt.Errorf("%w: token endpoint returned %d", ErrFailed, res.StatusCode)
	}
	var body struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return claims{}, fmt.Errorf("%w: token response", ErrFailed)
	}
	parts := strings.Split(body.IDToken, ".")
	if len(parts) != 3 {
		return claims{}, fmt.Errorf("%w: malformed ID token", ErrFailed)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims{}, fmt.Errorf("%w: malformed ID token", ErrFailed)
	}
	var c claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return claims{}, fmt.Errorf("%w: malformed ID token", ErrFailed)
	}
	return c, nil
}

// signInGoogle maps the Google subject to an account. A new subject creates an
// account unless the address already belongs to another account: accounts are
// never linked automatically.
func (s *Service) signInGoogle(ctx context.Context, c claims, accepted bool) (string, error) {
	email := NormalizeEmail(c.Email)
	var token string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		identity, err := q.FindIdentity(ctx, dbsql.FindIdentityParams{Provider: GoogleProvider, Subject: c.Subject})
		var user string
		switch {
		case err == nil:
			if identity.Disabled {
				return ErrDisabled
			}
			user = identity.ID
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		default:
			if !s.cfg.SignupOpen() {
				return ErrSignupClosed
			}
			if !accepted {
				return ErrPolicies
			}
			// Google verified the address, so an unverified password account for
			// it (possibly created by someone else) gives way. It has no workspace.
			if _, err := q.DeleteUnverifiedAccount(ctx, email); err != nil {
				return err
			}
			if used, err := q.EmailInUse(ctx, email); err != nil || used {
				if err == nil {
					err = ErrEmailInUse
				}
				return err
			}
			user, err = q.CreateAccount(ctx, dbsql.CreateAccountParams{
				Email: email, Name: cleanName(c.Name), EmailVerifiedAt: ts(time.Now()),
				TermsVersion: s.cfg.TermsVersion, PrivacyVersion: s.cfg.PrivacyVersion,
			})
			if isUniqueViolation(err) {
				return ErrEmailInUse
			}
			if err != nil {
				return err
			}
			if n, err := q.InsertIdentity(ctx, dbsql.InsertIdentityParams{Provider: GoogleProvider, Subject: c.Subject, UserID: user}); err != nil || n == 0 {
				if err == nil {
					err = fmt.Errorf("%w: concurrent sign-up", ErrFailed)
				}
				return err
			}
		}
		workspace, err := s.ensureWorkspace(ctx, q, user, "google")
		if err != nil {
			return err
		}
		token, err = s.store.StartSession(ctx, q, user, workspace)
		return err
	})
	return token, err
}

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}
