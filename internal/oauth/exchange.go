package oauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/jackc/pgx/v5/pgtype"
)

// Grant is a token endpoint response for the authorization code and refresh token grants.
type Grant struct {
	Token
	// RefreshToken is empty when the provider kept the previous one.
	RefreshToken string
	// IDToken is returned by OpenID Connect providers (Google).
	IDToken string
}

// EndpointError is a failed token endpoint request.
type EndpointError struct {
	Status          int
	RetryAfterValue string
}

func (e *EndpointError) Error() string {
	return fmt.Sprintf("OAuth token request failed (status %d)", e.Status)
}

// Class implements connector.ClassifiedError. A rejected grant means the
// connection must be authorized again.
func (e *EndpointError) Class() connector.ErrorClass {
	switch {
	case e.Status == 0:
		return connector.ErrUnreachable
	case e.Status == 429:
		return connector.ErrRateLimited
	case e.Status >= 400 && e.Status < 500:
		return connector.ErrAuthentication
	default:
		return connector.ErrRemote
	}
}

func (e *EndpointError) RetryAfter() time.Duration {
	if seconds, err := strconv.ParseUint(e.RetryAfterValue, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	return 0
}

// ErrNotAuthorized is returned for an authorization code connection that has
// no refresh token yet.
var ErrNotAuthorized = &EndpointError{Status: 401}

// Exchange posts a form to a token endpoint. Parameters travel in the form
// body, never in the URL, so that secrets do not reach access logs.
func Exchange(ctx context.Context, client *http.Client, endpoint string, form url.Values) (Grant, error) {
	return exchange(ctx, client, endpoint, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
}

// ExchangeJSON posts the JSON token request required by Atlassian Cloud.
func ExchangeJSON(ctx context.Context, client *http.Client, endpoint string, params url.Values) (Grant, error) {
	fields := make(map[string]string, len(params))
	for name := range params {
		fields[name] = params.Get(name)
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return Grant{}, err
	}
	return exchange(ctx, client, endpoint, "application/json", bytes.NewReader(data))
}

func exchange(ctx context.Context, client *http.Client, endpoint, contentType string, payload io.Reader) (Grant, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return Grant{}, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	issued := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return Grant{}, &EndpointError{}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Grant{}, &EndpointError{}
	}
	if resp.StatusCode != http.StatusOK {
		return Grant{}, &EndpointError{Status: resp.StatusCode, RetryAfterValue: resp.Header.Get("Retry-After")}
	}
	var body struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
	}
	if json.Unmarshal(data, &body) != nil || body.AccessToken == "" || len(body.AccessToken) > 16<<10 ||
		len(body.RefreshToken) > 16<<10 || len(body.IDToken) > 16<<10 ||
		!strings.EqualFold(body.TokenType, "bearer") || body.ExpiresIn <= 0 || body.ExpiresIn > 7*24*3600 {
		return Grant{}, &EndpointError{Status: 502}
	}
	return Grant{
		Token:        Token{AccessToken: body.AccessToken, Scope: body.Scope, ExpiresAt: issued.Add(time.Duration(body.ExpiresIn) * time.Second)},
		RefreshToken: body.RefreshToken, IDToken: body.IDToken,
	}, nil
}

// Random returns a URL-safe random value with 256 bits of entropy.
func Random() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Challenge is the PKCE S256 code challenge for a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Hash is the stored form of a state or binding value.
func Hash(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

// Store saves an access token obtained outside Token (right after an
// authorization code exchange), so the first API call does not refresh again.
func (m *Manager) Store(ctx context.Context, q *dbsql.Queries, workspace, connectionID string, token Token) error {
	if _, err := q.LockOAuthToken(ctx, connectionID); err != nil {
		return err
	}
	if err := q.StoreOAuthToken(ctx, dbsql.StoreOAuthTokenParams{
		ConnectionID: connectionID, KeyVersion: credential.Version,
		Ciphertext: m.cipher.Seal(workspace, binding(connectionID), token.AccessToken), Scope: token.Scope,
		ExpiresAt: pgtype.Timestamptz{Time: token.ExpiresAt, Valid: true},
	}); err != nil {
		return err
	}
	m.remember(connectionID, token.AccessToken, time.Now(), token.ExpiresAt)
	return nil
}
