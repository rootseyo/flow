package connection

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/oauth"
	"github.com/jackc/pgx/v5"
)

type jiraCloudChoices struct {
	Sites []JiraCloudSite
	Grant oauth.Grant
}

func (s *Service) jiraCloudAuthorizationQuery(state string) url.Values {
	return url.Values{
		"response_type": {"code"}, "redirect_uri": {s.redirectURI()}, "state": {state},
		"client_id": {s.Atlassian.ClientID}, "scope": {atlassianScopes},
		"audience": {"api.atlassian.com"}, "prompt": {"consent"},
	}
}

// BeginJiraCloudConnection starts consent before there is a site or connection.
func (s *Service) BeginJiraCloudConnection(ctx context.Context, actor auth.Identity) (Authorization, error) {
	if s.Atlassian == nil {
		return Authorization{}, jira.ErrInput("jira_cloud_not_configured")
	}
	state, binding := oauth.Random(), oauth.Random()
	q := dbsql.New(s.pool)
	if err := q.DeleteExpiredJiraCloudAuthorizations(ctx); err != nil {
		return Authorization{}, err
	}
	err := q.CreateJiraCloudAuthorization(ctx, dbsql.CreateJiraCloudAuthorizationParams{
		ID: credential.NewID(), StateHash: oauth.Hash(state), BindingHash: oauth.Hash(binding),
		WorkspaceID: actor.WorkspaceID, UserID: actor.UserID,
	})
	return Authorization{URL: atlassianAuthorize + "?" + s.jiraCloudAuthorizationQuery(state).Encode(), Binding: binding}, err
}

// CompleteJiraCloudConnection claims the browser-bound state once. A blank ID
// on success means the browser still needs to choose one of the granted sites.
// pgx.ErrNoRows means the callback may belong to the existing connection flow.
func (s *Service) CompleteJiraCloudConnection(ctx context.Context, state, binding, code string) (string, error) {
	if state == "" || binding == "" || code == "" || len(code) > 4096 {
		return "", ErrAuthorizationFailed
	}
	q := dbsql.New(s.pool)
	pending, err := q.ClaimJiraCloudAuthorization(ctx, dbsql.ClaimJiraCloudAuthorizationParams{
		StateHash: oauth.Hash(state), BindingHash: oauth.Hash(binding),
	})
	if err != nil {
		return "", err
	}
	if s.Atlassian == nil {
		return "", ErrAuthorizationFailed
	}
	actor := auth.Identity{WorkspaceID: pending.WorkspaceID, UserID: pending.UserID}
	if err := jiraCloudAdministrator(ctx, q, actor); err != nil {
		return "", err
	}
	issued, err := oauth.ExchangeJSON(ctx, s.jira.HTTP(), atlassianToken, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.redirectURI()},
		"client_id": {s.Atlassian.ClientID}, "client_secret": {s.Atlassian.ClientSecret},
	})
	if err != nil || issued.RefreshToken == "" {
		return "", ErrAuthorizationFailed
	}
	sites, err := s.jiraCloudSites(ctx, issued.AccessToken)
	if err != nil {
		return "", err
	}
	switch len(sites) {
	case 0:
		return "", jira.ErrInput("jira_cloud_no_sites")
	case 1:
		var id string
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			q := dbsql.New(tx)
			var err error
			id, err = s.saveJiraCloudConnection(ctx, q, actor, sites[0], issued)
			if err != nil {
				return err
			}
			return q.DeleteJiraCloudAuthorization(ctx, pending.ID)
		})
		return s.testJiraCloudConnection(ctx, actor, id, err)
	default:
		// Keep the grant on the server while the user chooses from their sites.
		data, err := json.Marshal(jiraCloudChoices{Sites: sites, Grant: issued})
		if err != nil {
			return "", err
		}
		rows, err := q.SaveJiraCloudSiteChoices(ctx, dbsql.SaveJiraCloudSiteChoicesParams{
			ID: pending.ID, Ciphertext: s.cipher.Seal(actor.WorkspaceID, pending.ID, string(data)),
		})
		if err == nil && rows == 0 {
			err = ErrAuthorizationFailed
		}
		return "", err
	}
}

func (s *Service) JiraCloudSiteChoices(ctx context.Context, actor auth.Identity, binding string) ([]JiraCloudSite, error) {
	row, err := dbsql.New(s.pool).GetJiraCloudSiteChoices(ctx, dbsql.GetJiraCloudSiteChoicesParams{
		BindingHash: oauth.Hash(binding), WorkspaceID: actor.WorkspaceID, UserID: actor.UserID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return []JiraCloudSite{}, nil
	}
	if err != nil {
		return nil, err
	}
	choices, err := s.openJiraCloudChoices(actor.WorkspaceID, row.ID, row.Ciphertext)
	return choices.Sites, err
}

func (s *Service) SelectJiraCloudSite(ctx context.Context, actor auth.Identity, binding, siteID string) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		row, err := q.TakeJiraCloudSiteChoices(ctx, dbsql.TakeJiraCloudSiteChoicesParams{
			BindingHash: oauth.Hash(binding), WorkspaceID: actor.WorkspaceID, UserID: actor.UserID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return jira.ErrInput("jira_cloud_choice_expired")
		}
		if err != nil {
			return err
		}
		choices, err := s.openJiraCloudChoices(actor.WorkspaceID, row.ID, row.Ciphertext)
		if err != nil {
			return err
		}
		for _, site := range choices.Sites {
			if site.ID == siteID {
				id, err = s.saveJiraCloudConnection(ctx, q, actor, site, choices.Grant)
				return err
			}
		}
		return jira.ErrInput("jira_cloud_site_not_granted")
	})
	return s.testJiraCloudConnection(ctx, actor, id, err)
}

func (s *Service) openJiraCloudChoices(workspace, id string, ciphertext []byte) (jiraCloudChoices, error) {
	var choices jiraCloudChoices
	data, err := s.cipher.Open(workspace, id, credential.Version, ciphertext)
	if err != nil {
		return choices, err
	}
	err = json.Unmarshal([]byte(data), &choices)
	return choices, err
}

func jiraCloudAdministrator(ctx context.Context, q *dbsql.Queries, actor auth.Identity) error {
	_, err := q.JiraCloudConnectionAdministrator(ctx, dbsql.JiraCloudConnectionAdministratorParams{
		WorkspaceID: actor.WorkspaceID, UserID: actor.UserID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return jira.ErrInput("administrator_required")
	}
	return err
}

func (s *Service) saveJiraCloudConnection(ctx context.Context, q *dbsql.Queries, actor auth.Identity, site JiraCloudSite, issued oauth.Grant) (string, error) {
	if err := jiraCloudAdministrator(ctx, q, actor); err != nil {
		return "", err
	}
	if err := s.Limits.CheckNewConnection(ctx, q, actor.WorkspaceID); err != nil {
		return "", err
	}
	id := credential.NewID()
	name := strings.TrimSpace(site.Name)
	if len(name) > 120 {
		name = strings.TrimPrefix(site.URL, "https://")
	}
	params := dbsql.CreateJiraCloudConnectionParams{ID: id, WorkspaceID: actor.WorkspaceID, Name: name, Site: site.URL, CloudID: site.ID}
	if _, err := q.CreateJiraCloudConnection(ctx, params); errors.Is(err, pgx.ErrNoRows) {
		params.Name = strings.TrimPrefix(site.URL, "https://") + " (" + id[:8] + ")"
		if _, err := q.CreateJiraCloudConnection(ctx, params); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	data, _ := json.Marshal(grant{RefreshToken: issued.RefreshToken})
	if err := q.PutCredential(ctx, dbsql.PutCredentialParams{
		ConnectionID: id, KeyVersion: credential.Version, Ciphertext: s.cipher.Seal(actor.WorkspaceID, id, string(data)),
	}); err != nil {
		return "", err
	}
	if err := s.tokens.Store(ctx, q, actor.WorkspaceID, id, issued.Token); err != nil {
		return "", err
	}
	if err := q.MarkConnectionAuthorized(ctx, dbsql.MarkConnectionAuthorizedParams{ID: id}); err != nil {
		return "", err
	}
	return id, audit(ctx, q, actor, id, "connection.created")
}

func (s *Service) testJiraCloudConnection(ctx context.Context, actor auth.Identity, id string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	// Learn the account's time zone for Jira polling, as in reauthorization.
	_, _ = s.Test(ctx, Ref{Workspace: actor.WorkspaceID, ID: id})
	return id, nil
}
