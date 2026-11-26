// Package confluence is the Confluence Cloud connector. It authenticates with
// Atlassian service account OAuth 2.0 client credentials and calls the REST
// API through api.atlassian.com, as Atlassian documents for service accounts.
package confluence

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/BrightNetworks-kr/B-Flow/connectors/internal/rest"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

const Type = "confluence"

var cloudID = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)
var spaceKey = regexp.MustCompile(`^~?[A-Za-z0-9_]{1,255}$`)
var numericID = regexp.MustCompile(`^[0-9]{1,25}$`)

func Descriptor() connector.Descriptor {
	return connector.Descriptor{
		Type: Type,
		Name: "Confluence Cloud",
		AuthMethods: []connector.AuthMethod{
			{Type: "oauth_client_credentials", Support: connector.PendingVerification, Note: "Service account OAuth 2.0 (2LO). Atlassian has not confirmed use by distributed third-party products."},
		},
		Capabilities: []connector.Capability{connector.CapAuthentication, connector.CapConnectionTest, connector.CapWriteActions},
		EventTypes:   []connector.EventType{},
	}
}

// ValidCloudID checks a Confluence site's cloud ID.
func ValidCloudID(id string) bool { return cloudID.MatchString(id) }

type Client struct{ http *http.Client }

func New(client *http.Client) *Client { return &Client{http: client} }

func base(cloud string) (string, error) {
	if !cloudID.MatchString(cloud) {
		return "", rest.InputError("invalid_confluence_cloud_id")
	}
	return "https://api.atlassian.com/ex/confluence/" + strings.ToLower(cloud) + "/wiki", nil
}

func (c *Client) call(ctx context.Context, cloud string, auth connector.AuthProvider, method, path string, body any, write bool) (json.RawMessage, error) {
	root, err := base(cloud)
	if err != nil {
		return nil, err
	}
	return rest.Call(ctx, c.http, auth, method, root+path, body, write)
}

// Test reads the account the connection acts as.
func (c *Client) Test(ctx context.Context, cloud string, auth connector.AuthProvider) (connector.Identity, error) {
	data, err := c.call(ctx, cloud, auth, http.MethodGet, "/rest/api/user/current", nil, false)
	if err != nil {
		return connector.Identity{}, err
	}
	var user struct {
		AccountID   string `json:"accountId"`
		DisplayName string `json:"displayName"`
		PublicName  string `json:"publicName"`
	}
	if json.Unmarshal(data, &user) != nil || user.AccountID == "" {
		return connector.Identity{}, &rest.Error{Status: 502}
	}
	if user.DisplayName == "" {
		user.DisplayName = user.PublicName
	}
	return connector.Identity{AccountID: user.AccountID, DisplayName: user.DisplayName}, nil
}

// Page identifies a page.
type Page struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url,omitempty"`
}

// NewPage is a page to create. Body is plain text; each line becomes a paragraph.
type NewPage struct {
	Space    string
	Title    string
	Body     string
	ParentID string
}

func validTitle(title string) bool {
	if title == "" || len(title) > 255 || strings.TrimSpace(title) != title {
		return false
	}
	return strings.IndexFunc(title, unicode.IsControl) < 0
}

// SpaceID resolves a space key to the ID the v2 API expects.
func (c *Client) SpaceID(ctx context.Context, cloud string, auth connector.AuthProvider, key string) (string, error) {
	if !spaceKey.MatchString(key) {
		return "", rest.InputError("invalid_confluence_space")
	}
	data, err := c.call(ctx, cloud, auth, http.MethodGet, "/api/v2/spaces?"+url.Values{"keys": {key}, "limit": {"1"}}.Encode(), nil, false)
	if err != nil {
		return "", err
	}
	var page struct {
		Results []struct {
			ID string `json:"id"`
		} `json:"results"`
	}
	if json.Unmarshal(data, &page) != nil {
		return "", &rest.Error{Status: 502}
	}
	if len(page.Results) == 0 || !numericID.MatchString(page.Results[0].ID) {
		return "", rest.InputError("confluence_space_not_found")
	}
	return page.Results[0].ID, nil
}

// Validate checks a page before anything is sent.
func (p NewPage) Validate() error {
	switch {
	case !spaceKey.MatchString(p.Space):
		return rest.InputError("invalid_confluence_space")
	case !validTitle(p.Title):
		return rest.InputError("invalid_confluence_title")
	case len(p.Body) > 64<<10:
		return rest.InputError("confluence_body_too_long")
	case p.ParentID != "" && !numericID.MatchString(p.ParentID):
		return rest.InputError("invalid_confluence_page")
	}
	return nil
}

// CreatePage creates a page in the space, under ParentID when given.
func (c *Client) CreatePage(ctx context.Context, cloud string, auth connector.AuthProvider, spaceID string, p NewPage) (Page, error) {
	if err := p.Validate(); err != nil {
		return Page{}, err
	}
	body := map[string]any{
		"spaceId": spaceID, "status": "current", "title": p.Title,
		"body": map[string]string{"representation": "storage", "value": Storage(p.Body)},
	}
	if p.ParentID != "" {
		body["parentId"] = p.ParentID
	}
	data, err := c.call(ctx, cloud, auth, http.MethodPost, "/api/v2/pages", body, true)
	if err != nil {
		return Page{}, err
	}
	return decodePage(data)
}

// FindPage looks for a page by exact title in a space. Titles are unique within a space.
func (c *Client) FindPage(ctx context.Context, cloud string, auth connector.AuthProvider, spaceID, title string) (Page, bool, error) {
	query := url.Values{"space-id": {spaceID}, "title": {title}, "limit": {"1"}}
	data, err := c.call(ctx, cloud, auth, http.MethodGet, "/api/v2/pages?"+query.Encode(), nil, false)
	if err != nil {
		return Page{}, false, err
	}
	var page struct {
		Results []json.RawMessage `json:"results"`
	}
	if json.Unmarshal(data, &page) != nil {
		return Page{}, false, &rest.Error{Status: 502}
	}
	if len(page.Results) == 0 {
		return Page{}, false, nil
	}
	found, err := decodePage(page.Results[0])
	return found, err == nil, err
}

func decodePage(data json.RawMessage) (Page, error) {
	var page struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Links struct {
			Base  string `json:"base"`
			WebUI string `json:"webui"`
		} `json:"_links"`
	}
	if json.Unmarshal(data, &page) != nil || !numericID.MatchString(page.ID) {
		return Page{}, &rest.Error{Status: 502}
	}
	result := Page{ID: page.ID, Title: page.Title}
	if strings.HasPrefix(page.Links.Base, "https://") && strings.HasPrefix(page.Links.WebUI, "/") {
		result.URL = page.Links.Base + page.Links.WebUI
	}
	return result, nil
}

// ValidComment checks a footer comment before anything is sent.
func ValidComment(pageID, text string) error {
	if !numericID.MatchString(pageID) {
		return rest.InputError("invalid_confluence_page")
	}
	if strings.TrimSpace(text) == "" || len(text) > 16000 {
		return rest.InputError("invalid_comment")
	}
	return nil
}

// AddComment adds a footer comment to a page.
func (c *Client) AddComment(ctx context.Context, cloud string, auth connector.AuthProvider, pageID, text string) (string, error) {
	if err := ValidComment(pageID, text); err != nil {
		return "", err
	}
	data, err := c.call(ctx, cloud, auth, http.MethodPost, "/api/v2/footer-comments", map[string]any{
		"pageId": pageID, "body": map[string]string{"representation": "storage", "value": Storage(text)},
	}, true)
	if err != nil {
		return "", err
	}
	var comment struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &comment)
	return comment.ID, nil
}

// FindComment looks for a recent footer comment with exactly this text. It is
// used after an uncertain write so that a comment is not posted twice.
func (c *Client) FindComment(ctx context.Context, cloud string, auth connector.AuthProvider, pageID, text string) (string, bool, error) {
	if err := ValidComment(pageID, text); err != nil {
		return "", false, err
	}
	query := url.Values{"body-format": {"storage"}, "sort": {"-created-date"}, "limit": {"25"}}
	data, err := c.call(ctx, cloud, auth, http.MethodGet, "/api/v2/pages/"+pageID+"/footer-comments?"+query.Encode(), nil, false)
	if err != nil {
		return "", false, err
	}
	var page struct {
		Results []struct {
			ID   string `json:"id"`
			Body struct {
				Storage struct {
					Value string `json:"value"`
				} `json:"storage"`
			} `json:"body"`
		} `json:"results"`
	}
	if json.Unmarshal(data, &page) != nil {
		return "", false, &rest.Error{Status: 502}
	}
	want := Storage(text)
	for _, comment := range page.Results {
		if comment.Body.Storage.Value == want {
			return comment.ID, true, nil
		}
	}
	return "", false, nil
}

// Storage converts plain text to Confluence storage format: escaped text, one paragraph per line.
func Storage(text string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		b.WriteString("<p>" + html.EscapeString(line) + "</p>")
	}
	return b.String()
}
