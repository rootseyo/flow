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

func (s *Service) jiraCloudID(ctx context.Context, site, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, atlassianResources, nil)
	if err != nil {
		return "", ErrAuthorizationFailed
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := s.jira.HTTP().Do(req)
	if err != nil {
		return "", ErrAuthorizationFailed
	}
	defer resp.Body.Close()
	var resources []struct {
		ID     string   `json:"id"`
		URL    string   `json:"url"`
		Scopes []string `json:"scopes"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&resources) != nil {
		return "", ErrAuthorizationFailed
	}
	for _, resource := range resources {
		host, err := jira.CloudSite(resource.URL)
		if err != nil || host != site || !slices.Contains(resource.Scopes, "read:jira-work") {
			continue
		}
		cfg := jira.Config{AuthType: jira.OAuthAuthorizationCode, Site: site, CloudID: resource.ID}
		if _, err := cfg.BaseURL(); err == nil {
			return resource.ID, nil
		}
	}
	return "", jira.ErrInput("jira_cloud_site_not_granted")
}
