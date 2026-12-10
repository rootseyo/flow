package connection

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
)

const (
	atlassianAuthorize = "https://auth.atlassian.com/authorize"
	atlassianToken     = "https://auth.atlassian.com/oauth/token"
	atlassianResources = "https://api.atlassian.com/oauth/token/accessible-resources"
	atlassianScopes    = "offline_access read:jira-user read:jira-work write:jira-work"
)

// AtlassianApp is BrightFlow's OAuth client registered with Atlassian.
type AtlassianApp struct{ ClientID, ClientSecret string }

func AtlassianFromEnvironment() (*AtlassianApp, error) {
	id := strings.TrimSpace(os.Getenv("BRIGHTFLOW_ATLASSIAN_CLIENT_ID"))
	path := os.Getenv("BRIGHTFLOW_ATLASSIAN_CLIENT_SECRET_FILE")
	if id == "" && path == "" {
		return nil, nil
	}
	if id == "" || path == "" {
		return nil, errors.New("both Atlassian OAuth client ID and secret file are required")
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(data)) == "" {
		return nil, errors.New("cannot load the Atlassian OAuth client secret")
	}
	return &AtlassianApp{ClientID: id, ClientSecret: strings.TrimSpace(string(data))}, nil
}

type JiraCloudSite struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

func (s *Service) jiraCloudSites(ctx context.Context, token string) ([]JiraCloudSite, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, atlassianResources, nil)
	if err != nil {
		return nil, ErrAuthorizationFailed
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := s.jira.HTTP().Do(req)
	if err != nil {
		return nil, ErrAuthorizationFailed
	}
	defer resp.Body.Close()
	var resources []struct {
		JiraCloudSite
		Scopes []string `json:"scopes"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&resources) != nil {
		return nil, ErrAuthorizationFailed
	}
	sites := []JiraCloudSite{}
	seen := make(map[string]bool)
	for _, resource := range resources {
		host, err := jira.CloudSite(resource.URL)
		if err != nil || !slices.Contains(resource.Scopes, "read:jira-work") {
			continue
		}
		cfg := jira.Config{AuthType: jira.OAuthAuthorizationCode, Site: host, CloudID: resource.ID}
		id := strings.ToLower(resource.ID)
		if _, err := cfg.BaseURL(); err == nil && !seen[id] {
			seen[id] = true
			name := strings.TrimSpace(resource.Name)
			if name == "" {
				name = strings.TrimPrefix(host, "https://")
			}
			sites = append(sites, JiraCloudSite{ID: id, Name: name, URL: host})
		}
	}
	return sites, nil
}

func (s *Service) jiraCloudID(ctx context.Context, site, token string) (string, error) {
	sites, err := s.jiraCloudSites(ctx, token)
	if err != nil {
		return "", err
	}
	for _, candidate := range sites {
		if candidate.URL == site {
			return candidate.ID, nil
		}
	}
	return "", jira.ErrInput("jira_cloud_site_not_granted")
}
