// Package oauth manages OAuth 2.0 access tokens for connections: client
// credentials (Atlassian service accounts) and refresh tokens obtained with the
// authorization code flow (Jira Data Center, Google).
package oauth

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/usage"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Tokens are renewed when less than this share of their lifetime remains,
// bounded by refreshMargin. Lifetimes always come from the token response.
const (
	refreshMargin = 5 * time.Minute
	refreshShare  = 5
)

type Manager struct {
	pool   *pgxpool.Pool
	cipher *credential.Cipher
	mu     sync.Mutex
	cache  map[string]cached
	// flights serializes token work per connection inside this process, so that
	// waiting goroutines do not each hold a database connection.
	flights map[string]*sync.Mutex
}

type cached struct {
	token  string
	renew  time.Time
	expiry time.Time
}

func New(pool *pgxpool.Pool, cipher *credential.Cipher) *Manager {
	return &Manager{pool: pool, cipher: cipher, cache: map[string]cached{}, flights: map[string]*sync.Mutex{}}
}

// Token is an access token and its lifetime, which always comes from the token response.
type Token struct {
	AccessToken string
	Scope       string
	ExpiresAt   time.Time
}

// Credentials identify one connection and how to obtain a new access token for it.
type Credentials struct {
	Workspace    string
	ConnectionID string
	// Request obtains a new access token. It runs while the connection's token
	// row is locked, inside that transaction, so a rotated refresh token can be
	// stored atomically with q.
	Request func(ctx context.Context, q *dbsql.Queries) (Token, error)
}

// Provider returns an AuthProvider that authorizes requests with a cached access token.
func (m *Manager) Provider(c Credentials) connector.AuthProvider { return &provider{m: m, c: c} }

type provider struct {
	m *Manager
	c Credentials
}

func (p *provider) Authorize(ctx context.Context, req *http.Request) error {
	token, err := p.m.Token(ctx, p.c)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

// Invalidate drops a token the API rejected so that the next request obtains a new one.
func (p *provider) Invalidate(ctx context.Context) error {
	p.m.forget(p.c.ConnectionID)
	return dbsql.New(p.m.pool).ClearOAuthToken(ctx, p.c.ConnectionID)
}

func (m *Manager) forget(id string) {
	m.mu.Lock()
	delete(m.cache, id)
	m.mu.Unlock()
}

func renewAt(obtained, expiry time.Time) time.Time {
	margin := min(refreshMargin, expiry.Sub(obtained)/refreshShare)
	return expiry.Add(-margin)
}

func binding(id string) string { return id + "/oauth-access-token" }

// Token returns a valid access token. Requests for the same connection are
// serialized by a row lock, so concurrent workers in any process share one token request.
func (m *Manager) Token(ctx context.Context, c Credentials) (string, error) {
	if token, ok := m.cached(c.ConnectionID); ok {
		return token, nil
	}
	m.mu.Lock()
	flight, ok := m.flights[c.ConnectionID]
	if !ok {
		flight = &sync.Mutex{}
		m.flights[c.ConnectionID] = flight
	}
	m.mu.Unlock()
	flight.Lock()
	defer flight.Unlock()
	if token, ok := m.cached(c.ConnectionID); ok {
		return token, nil
	}
	var token string
	var requestErr error
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		row, err := q.LockOAuthToken(ctx, c.ConnectionID)
		if err != nil {
			return err
		}
		if row.Ciphertext != nil && row.ObtainedAt.Valid && time.Now().Before(renewAt(row.ObtainedAt.Time, row.ExpiresAt.Time)) {
			token, err = m.cipher.Open(c.Workspace, binding(c.ConnectionID), row.KeyVersion, row.Ciphertext)
			if err == nil {
				m.remember(c.ConnectionID, token, row.ObtainedAt.Time, row.ExpiresAt.Time)
				return nil
			}
		}
		started := time.Now()
		issued, err := c.Request(ctx, q)
		// Record on the same connection: the row lock holder must not wait for another pooled connection.
		usage.Record(ctx, q, c.ConnectionID, usage.Auth, started, err)
		if err != nil {
			requestErr = err
			return nil
		}
		token = issued.AccessToken
		m.remember(c.ConnectionID, token, started, issued.ExpiresAt)
		return q.StoreOAuthToken(ctx, dbsql.StoreOAuthTokenParams{
			ConnectionID: c.ConnectionID, KeyVersion: credential.Version,
			Ciphertext: m.cipher.Seal(c.Workspace, binding(c.ConnectionID), token), Scope: issued.Scope,
			ExpiresAt: pgtype.Timestamptz{Time: issued.ExpiresAt, Valid: true},
		})
	})
	if err != nil {
		m.forget(c.ConnectionID)
		return "", err
	}
	if requestErr != nil {
		status := usage.Status(requestErr)
		if status == "" {
			status = "AUTHENTICATION_FAILED"
		}
		_ = dbsql.New(m.pool).RecordConnectionOutcome(context.WithoutCancel(ctx), dbsql.RecordConnectionOutcomeParams{
			ID: c.ConnectionID, Status: status, LastError: "oauth_token_request_failed",
		})
		return "", requestErr
	}
	return token, nil
}

func (m *Manager) cached(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.cache[id]
	return entry.token, ok && time.Now().Before(entry.renew)
}

func (m *Manager) remember(id, token string, obtained, expiry time.Time) {
	m.mu.Lock()
	m.cache[id] = cached{token: token, renew: renewAt(obtained, expiry), expiry: expiry}
	m.mu.Unlock()
}
