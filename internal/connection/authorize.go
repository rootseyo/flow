package connection

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/BrightNetworks-kr/B-Flow/connectors/gmail"
	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/oauth"
	"github.com/jackc/pgx/v5"
)

// CallbackPath is where providers return after authorization. Register
// PublicURL+CallbackPath as the redirect URI (the Jira Data Center incoming
// link, and the Google OAuth client for Gmail).
const CallbackPath = "/api/connections/oauth/callback"

// DataCenterScope is the Jira Data Center OAuth 2.0 scope. WRITE implies READ;
// the authorizing user's own permissions still apply.
const DataCenterScope = "WRITE"

// ErrAuthorizationFailed covers every callback failure; the reason is not shown to the browser.
var ErrAuthorizationFailed = errors.New("authorization_failed")

func (s *Service) redirectURI() string { return strings.TrimSuffix(s.PublicURL, "/") + CallbackPath }

// Authorization is a started authorization: the browser is sent to URL and
// keeps Binding in a cookie until the provider redirects back.
type Authorization struct {
	URL     string `json:"url"`
	Binding string `json:"-"`
}

// BeginAuthorization starts the OAuth 2.0 authorization code flow (with PKCE)
// for an authorization code connection.
func (s *Service) BeginAuthorization(ctx context.Context, actor auth.Identity, id string) (Authorization, error) {
	row, err := dbsql.New(s.pool).GetConnection(ctx, dbsql.GetConnectionParams{WorkspaceID: actor.WorkspaceID, ID: id})
	if err != nil {
		return Authorization{}, err
	}
	if row.AuthType != jira.OAuthAuthorizationCode {
		return Authorization{}, jira.ErrInput("authorization_not_required")
	}
	state, binding, verifier := oauth.Random(), oauth.Random(), oauth.Random()
	query := url.Values{
		"response_type": {"code"}, "redirect_uri": {s.redirectURI()}, "state": {state},
		"code_challenge": {oauth.Challenge(verifier)}, "code_challenge_method": {"S256"},
	}
	var endpoint string
	switch row.Connector {
	case gmail.Type:
		if s.Google == nil {
			return Authorization{}, jira.ErrInput("gmail_not_configured")
		}
		endpoint = gmail.AuthURL
		query.Set("client_id", s.Google.ClientID)
		query.Set("scope", gmail.Scopes)
		// A refresh token is only issued with offline access and a fresh consent.
		query.Set("access_type", "offline")
		query.Set("prompt", "consent")
	case "jira":
		endpoint = config(row).OAuthURL() + "/authorize"
		query.Set("client_id", row.ClientID)
		query.Set("scope", DataCenterScope)
	default:
		return Authorization{}, jira.ErrInput("authorization_not_required")
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.DeleteExpiredConnectionAuthorizations(ctx); err != nil {
			return err
		}
		if err := q.CreateConnectionAuthorization(ctx, dbsql.CreateConnectionAuthorizationParams{
			StateHash: oauth.Hash(state), BindingHash: oauth.Hash(binding), ConnectionID: id, UserID: actor.UserID, Verifier: verifier,
		}); err != nil {
			return err
		}
		return audit(ctx, q, actor, id, "connection.authorization_started")
	})
	return Authorization{URL: endpoint + "?" + query.Encode(), Binding: binding}, err
}

// CompleteAuthorization exchanges the code returned to the callback and stores
// the refresh token. It returns the connection ID.
func (s *Service) CompleteAuthorization(ctx context.Context, state, binding, code string) (string, error) {
	if state == "" || binding == "" || code == "" || len(code) > 4096 {
		return "", ErrAuthorizationFailed
	}
	q := dbsql.New(s.pool)
	pending, err := q.TakeConnectionAuthorization(ctx, dbsql.TakeConnectionAuthorizationParams{StateHash: oauth.Hash(state), BindingHash: oauth.Hash(binding)})
	if err != nil {
		return "", ErrAuthorizationFailed
	}
	row, err := q.GetConnectionByID(ctx, pending.ConnectionID)
	if err != nil || row.AuthType != jira.OAuthAuthorizationCode {
		return "", ErrAuthorizationFailed
	}
	secret, err := s.cipher.Open(row.WorkspaceID, row.ID, row.KeyVersion, row.Ciphertext)
	if err != nil {
		return "", err
	}
	var stored grant
	if secret != "" && json.Unmarshal([]byte(secret), &stored) != nil {
		return "", ErrAuthorizationFailed
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.redirectURI()}, "code_verifier": {pending.Verifier}}
	endpoint, account := "", ""
	cfg := jira.Config{AuthType: row.AuthType, Site: row.Site, ClientID: row.ClientID}
	switch row.Connector {
	case gmail.Type:
		if s.Google == nil {
			return "", ErrAuthorizationFailed
		}
		endpoint = gmail.TokenURL
		form.Set("client_id", s.Google.ClientID)
		form.Set("client_secret", s.Google.ClientSecret)
	case "jira":
		endpoint = cfg.OAuthURL() + "/token"
		form.Set("client_id", row.ClientID)
		form.Set("client_secret", stored.ClientSecret)
	default:
		return "", ErrAuthorizationFailed
	}
	issued, err := oauth.Exchange(ctx, s.jira.HTTP(), endpoint, form)
	if err != nil || issued.RefreshToken == "" {
		return "", ErrAuthorizationFailed
	}
	if row.Connector == gmail.Type {
		if !gmail.GrantedSend(issued.Scope) {
			return "", jira.ErrInput("gmail_send_not_granted")
		}
		if account = gmail.Account(issued.IDToken, s.Google.ClientID); account == "" {
			return "", ErrAuthorizationFailed
		}
	}
	stored.RefreshToken = issued.RefreshToken
	data, _ := json.Marshal(stored)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.PutCredential(ctx, dbsql.PutCredentialParams{ConnectionID: row.ID, KeyVersion: credential.Version, Ciphertext: s.cipher.Seal(row.WorkspaceID, row.ID, string(data))}); err != nil {
			return err
		}
		if err := s.tokens.Store(ctx, q, row.WorkspaceID, row.ID, issued.Token); err != nil {
			return err
		}
		if err := q.MarkConnectionAuthorized(ctx, dbsql.MarkConnectionAuthorizedParams{ID: row.ID, Email: account}); err != nil {
			return err
		}
		return audit(ctx, q, auth.Identity{WorkspaceID: row.WorkspaceID, UserID: pending.UserID}, row.ID, "connection.authorized")
	})
	if err != nil {
		return "", err
	}
	if row.Connector == "jira" {
		// Learn the account's time zone, which JQL date bounds depend on.
		_, _ = s.Test(ctx, Ref{ID: row.ID, Workspace: row.WorkspaceID})
	}
	return row.ID, nil
}

// refresh obtains a new access token with the stored refresh token. Data
// Center rotates refresh tokens; the new one is stored in the same transaction.
func (s *Service) refresh(ctx context.Context, q *dbsql.Queries, workspace, id, connectorType string, cfg jira.Config) (oauth.Token, error) {
	row, err := q.GetCredential(ctx, id)
	if err != nil {
		return oauth.Token{}, err
	}
	secret, err := s.cipher.Open(workspace, id, row.KeyVersion, row.Ciphertext)
	if err != nil {
		return oauth.Token{}, err
	}
	var stored grant
	if json.Unmarshal([]byte(secret), &stored) != nil || stored.RefreshToken == "" {
		return oauth.Token{}, oauth.ErrNotAuthorized
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {stored.RefreshToken}}
	var endpoint string
	switch connectorType {
	case gmail.Type:
		if s.Google == nil {
			return oauth.Token{}, oauth.ErrNotAuthorized
		}
		endpoint = gmail.TokenURL
		form.Set("client_id", s.Google.ClientID)
		form.Set("client_secret", s.Google.ClientSecret)
	default:
		endpoint = cfg.OAuthURL() + "/token"
		form.Set("client_id", cfg.ClientID)
		form.Set("client_secret", stored.ClientSecret)
		form.Set("redirect_uri", s.redirectURI())
	}
	issued, err := oauth.Exchange(ctx, s.jira.HTTP(), endpoint, form)
	if err != nil {
		return oauth.Token{}, err
	}
	if issued.RefreshToken != "" && issued.RefreshToken != stored.RefreshToken {
		stored.RefreshToken = issued.RefreshToken
		data, _ := json.Marshal(stored)
		if err := q.PutCredential(ctx, dbsql.PutCredentialParams{ConnectionID: id, KeyVersion: credential.Version, Ciphertext: s.cipher.Seal(workspace, id, string(data))}); err != nil {
			return oauth.Token{}, err
		}
	}
	return issued.Token, nil
}
