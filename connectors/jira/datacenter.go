package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

// Jira Data Center serves REST API version 2. Its search uses offset
// pagination and comments are plain text, while Jira Cloud's version 3 uses
// token pagination and the Atlassian Document Format. These helpers present
// one shape to the rest of the connector.

// search runs a JQL search and returns {"issues": [...], "nextPageToken": "...", "isLast": bool}.
func (c *Client) search(ctx context.Context, config Config, auth connector.AuthProvider, body map[string]any) (json.RawMessage, error) {
	if !config.DataCenter() {
		return c.call(ctx, config, auth, http.MethodPost, "/search/jql", body, false)
	}
	start := 0
	if token, _ := body["nextPageToken"].(string); token != "" {
		value, err := strconv.Atoi(token)
		if err != nil || value < 0 || value > 1_000_000 {
			return nil, ErrInput("invalid_page_token")
		}
		start = value
	}
	request := map[string]any{"jql": body["jql"], "startAt": start, "maxResults": body["maxResults"]}
	if fields, ok := body["fields"]; ok {
		request["fields"] = fields
	}
	if properties, ok := body["properties"]; ok {
		request["properties"] = properties
	}
	data, err := c.call(ctx, config, auth, http.MethodPost, "/search", request, false)
	if err != nil {
		return nil, err
	}
	var page struct {
		StartAt int               `json:"startAt"`
		Total   int               `json:"total"`
		Issues  []json.RawMessage `json:"issues"`
	}
	if json.Unmarshal(data, &page) != nil {
		return nil, &UpstreamError{Status: 200}
	}
	next := page.StartAt + len(page.Issues)
	result := map[string]any{"issues": page.Issues, "isLast": len(page.Issues) == 0 || next >= page.Total}
	if page.Issues == nil {
		result["issues"] = []json.RawMessage{}
	}
	if result["isLast"] == false {
		result["nextPageToken"] = strconv.Itoa(next)
	}
	return json.Marshal(result)
}

// count returns {"count": n} for a JQL scope.
func (c *Client) count(ctx context.Context, config Config, auth connector.AuthProvider, jql string) (json.RawMessage, error) {
	if !config.DataCenter() {
		return c.call(ctx, config, auth, http.MethodPost, "/search/approximate-count", map[string]string{"jql": jql}, false)
	}
	data, err := c.call(ctx, config, auth, http.MethodPost, "/search", map[string]any{"jql": jql, "maxResults": 0, "fields": []string{"id"}}, false)
	if err != nil {
		return nil, err
	}
	var page struct {
		Total *int64 `json:"total"`
	}
	if json.Unmarshal(data, &page) != nil {
		return nil, &UpstreamError{Status: 200}
	}
	return json.Marshal(map[string]any{"count": page.Total})
}

// commentBody is a comment body in the format the deployment expects.
func commentBody(config Config, text string) any {
	if config.DataCenter() {
		return text
	}
	return document(text)
}

// myself reads the calling account. Data Center identifies users by key and has no account ID.
func (c *Client) myself(ctx context.Context, config Config, auth connector.AuthProvider) (connector.Identity, error) {
	data, err := c.call(ctx, config, auth, http.MethodGet, "/myself", nil, false)
	if err != nil {
		return connector.Identity{}, err
	}
	var account struct {
		connector.Identity
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	if json.Unmarshal(data, &account) != nil {
		return connector.Identity{}, &UpstreamError{}
	}
	identity := account.Identity
	if config.DataCenter() && identity.AccountID == "" {
		identity.AccountID = account.Key
		if identity.AccountID == "" {
			identity.AccountID = account.Name
		}
	}
	return identity, nil
}

// dataCenterMetadata maps a metadata resource to a Data Center path. Lists
// that Jira Cloud pages are returned whole by Data Center; they are wrapped as
// {"values": [...], "isLast": true} so callers see one shape.
func (c *Client) dataCenterMetadata(ctx context.Context, config Config, auth connector.AuthProvider, resource, key string) (json.RawMessage, error) {
	var path string
	wrap := false
	switch resource {
	case "projects":
		path, wrap = "/project", true
	case "fields":
		path = "/field"
	case "priorities":
		path, wrap = "/priority", true
	case "statuses":
		path = "/status"
	case "issue-types":
		if !numericID.MatchString(key) {
			return nil, ErrInput("invalid_project_id")
		}
		path = "/issue/createmeta/" + key + "/issuetypes"
	case "users":
		if key == "" || len(key) > 100 {
			return nil, ErrInput("invalid_user_query")
		}
		path = "/user/search?" + url.Values{"username": {key}, "maxResults": {"50"}}.Encode()
	case "components", "versions":
		if !regexpProject.MatchString(key) {
			return nil, ErrInput("invalid_project_id")
		}
		path, wrap = "/project/"+key+"/"+resource, true
	default:
		return nil, ErrInput("invalid_metadata_resource")
	}
	data, err := c.call(ctx, config, auth, http.MethodGet, path, nil, false)
	if err != nil || !wrap {
		return data, err
	}
	var values []json.RawMessage
	if json.Unmarshal(data, &values) != nil {
		return nil, &UpstreamError{Status: 200}
	}
	return json.Marshal(map[string]any{"values": values, "isLast": true})
}
