package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

var issueID = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9_]*-[0-9]+|[0-9]+)$`)
var regexpProject = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
var numericID = regexp.MustCompile(`^[0-9]{1,25}$`)

type Operation struct {
	Action        string                     `json:"action"`
	Issue         string                     `json:"issue"`
	JQL           string                     `json:"jql"`
	NextPageToken string                     `json:"nextPageToken"`
	Fields        map[string]json.RawMessage `json:"fields"`
	TargetStatus  string                     `json:"targetStatus"`
	TransitionID  string                     `json:"transitionId"`
	CommentID     string                     `json:"commentId"`
	Text          string                     `json:"text"`
}

func (o Operation) Mutates() bool {
	switch o.Action {
	case "create", "update", "transition", "comment", "update-comment":
		return true
	}
	return false
}

func (c *Client) Test(ctx context.Context, config Config, auth connector.AuthProvider) (json.RawMessage, error) {
	account, err := c.myself(ctx, config, auth)
	if err != nil {
		return nil, err
	}
	if account.AccountID == "" {
		return nil, &UpstreamError{}
	}
	if _, err := time.LoadLocation(account.TimeZone); err != nil || len(account.TimeZone) > 64 {
		account.TimeZone = ""
	}
	return json.Marshal(account)
}

func (c *Client) Execute(ctx context.Context, config Config, auth connector.AuthProvider, o Operation) (json.RawMessage, error) {
	issuePath := "/issue/" + o.Issue
	switch o.Action {
	case "get", "edit-fields", "update", "transition", "transitions", "comment", "update-comment":
		if len(o.Issue) > 100 || !issueID.MatchString(o.Issue) {
			return nil, ErrInput("invalid_issue")
		}
	}
	switch o.Action {
	case "get":
		return c.call(ctx, config, auth, http.MethodGet, issuePath, nil, false)
	case "edit-fields":
		return c.call(ctx, config, auth, http.MethodGet, issuePath+"/editmeta", nil, false)
	case "search":
		if strings.TrimSpace(o.JQL) == "" || len(o.JQL) > 4096 || len(o.NextPageToken) > 4096 {
			return nil, ErrInput("invalid_jql")
		}
		body := map[string]any{"jql": o.JQL, "maxResults": 25, "fields": []string{"summary", "status", "issuetype", "project", "assignee", "priority", "labels"}}
		if o.NextPageToken != "" {
			body["nextPageToken"] = o.NextPageToken
		}
		return c.search(ctx, config, auth, body)
	case "create", "update":
		if len(o.Fields) == 0 {
			return nil, ErrInput("missing_fields")
		}
		if _, exists := o.Fields["status"]; exists {
			return nil, ErrInput("use_transition")
		}
		method, path := http.MethodPost, "/issue"
		if o.Action == "update" {
			method, path = http.MethodPut, issuePath
		}
		return c.call(ctx, config, auth, method, path, map[string]any{"fields": o.Fields}, true)
	case "transitions":
		return c.call(ctx, config, auth, http.MethodGet, issuePath+"/transitions?expand=transitions.fields", nil, false)
	case "transition":
		return c.transition(ctx, config, auth, o, issuePath)
	case "comment", "update-comment":
		if strings.TrimSpace(o.Text) == "" || len(o.Text) > 16000 {
			return nil, ErrInput("invalid_comment")
		}
		method, path := http.MethodPost, issuePath+"/comment"
		if o.Action == "update-comment" {
			if !numericID.MatchString(o.CommentID) {
				return nil, ErrInput("invalid_comment_id")
			}
			method, path = http.MethodPut, path+"/"+o.CommentID
		}
		return c.call(ctx, config, auth, method, path, map[string]any{"body": commentBody(config, o.Text)}, true)
	default:
		return nil, ErrInput("invalid_jira_action")
	}
}

type transition struct {
	ID        string `json:"id"`
	Available *bool  `json:"isAvailable"`
	To        struct {
		ID   string
		Name string
	}
	Fields map[string]struct {
		Required        bool
		HasDefaultValue bool
	}
}

func (c *Client) transition(ctx context.Context, config Config, auth connector.AuthProvider, o Operation, issuePath string) (json.RawMessage, error) {
	if o.TransitionID == "" && strings.TrimSpace(o.TargetStatus) == "" {
		return nil, ErrInput("missing_transition_target")
	}
	data, err := c.Execute(ctx, config, auth, Operation{Action: "transitions", Issue: o.Issue})
	if err != nil {
		return nil, err
	}
	var response struct{ Transitions []transition }
	if json.Unmarshal(data, &response) != nil {
		return nil, &UpstreamError{}
	}
	var selected *transition
	for _, option := range response.Transitions {
		if (option.Available != nil && !*option.Available) || option.ID == "" ||
			(o.TransitionID != "" && option.ID != o.TransitionID) ||
			(o.TargetStatus != "" && option.To.ID != o.TargetStatus && !strings.EqualFold(option.To.Name, o.TargetStatus)) {
			continue
		}
		if selected != nil {
			return nil, ErrInput("ambiguous_transition")
		}
		selected = &option
	}
	if selected == nil {
		return nil, ErrInput("transition_unavailable")
	}
	for key, field := range selected.Fields {
		raw := o.Fields[key]
		if field.Required && !field.HasDefaultValue && (len(raw) == 0 || string(raw) == "null" || string(raw) == `""`) {
			return nil, ErrInput("missing_transition_fields")
		}
	}
	if _, exists := o.Fields["status"]; exists {
		return nil, ErrInput("use_transition")
	}
	body := map[string]any{"transition": map[string]string{"id": selected.ID}}
	if len(o.Fields) != 0 {
		body["fields"] = o.Fields
	}
	return c.call(ctx, config, auth, http.MethodPost, issuePath+"/transitions", body, true)
}

func document(text string) map[string]any {
	paragraphs := make([]map[string]any, 0)
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		p := map[string]any{"type": "paragraph"}
		if line != "" {
			p["content"] = []map[string]string{{"type": "text", "text": line}}
		}
		paragraphs = append(paragraphs, p)
	}
	return map[string]any{"type": "doc", "version": 1, "content": paragraphs}
}

func (c *Client) Metadata(ctx context.Context, config Config, auth connector.AuthProvider, resource, key string, start int) (json.RawMessage, error) {
	if start < 0 || start > 1000000 {
		return nil, ErrInput("invalid_metadata_page")
	}
	if config.DataCenter() {
		return c.dataCenterMetadata(ctx, config, auth, resource, key)
	}
	page := url.Values{"startAt": {strconv.Itoa(start)}, "maxResults": {"50"}}
	var path string
	switch resource {
	case "projects":
		path = "/project/search?" + page.Encode()
	case "fields":
		path = "/field"
	case "priorities":
		path = "/priority/search?" + page.Encode()
	case "statuses":
		path = "/status"
	case "issue-types":
		if !numericID.MatchString(key) {
			return nil, ErrInput("invalid_project_id")
		}
		path = "/issuetype/project?projectId=" + key
	case "users":
		if strings.TrimSpace(key) == "" || len(key) > 100 {
			return nil, ErrInput("invalid_user_query")
		}
		page.Set("query", key)
		path = "/user/search?" + page.Encode()
	case "components", "versions":
		if !regexpProject.MatchString(key) {
			return nil, ErrInput("invalid_project_id")
		}
		endpoint := map[string]string{"components": "component", "versions": "version"}[resource]
		path = "/project/" + key + "/" + endpoint + "?" + page.Encode()
	default:
		return nil, ErrInput("invalid_metadata_resource")
	}
	return c.call(ctx, config, auth, http.MethodGet, path, nil, false)
}

// IssueSummary is one search result as workflow nodes see it.
type IssueSummary struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Summary  string `json:"summary"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
	Assignee string `json:"assignee"`
	// AssigneeAccountID lets the stored name be found again when Atlassian asks
	// for its erasure (ADR 0033). Empty for Jira Data Center.
	AssigneeAccountID string `json:"assigneeAccountId"`
	Updated           string `json:"updated"`
}

// SearchIssues returns up to limit issues matching a JQL query, in the query's order.
func (c *Client) SearchIssues(ctx context.Context, config Config, auth connector.AuthProvider, jql string, limit int) ([]IssueSummary, bool, error) {
	if strings.TrimSpace(jql) == "" || len(jql) > 4096 {
		return nil, false, ErrInput("invalid_jql")
	}
	if limit < 1 || limit > 50 {
		return nil, false, ErrInput("invalid_max_results")
	}
	data, err := c.search(ctx, config, auth, map[string]any{
		"jql": jql, "maxResults": limit, "fields": []string{"summary", "status", "priority", "assignee", "updated"},
	})
	if err != nil {
		return nil, false, err
	}
	var page struct {
		Issues []struct {
			ID     string `json:"id"`
			Key    string `json:"key"`
			Fields struct {
				Summary  string                 `json:"summary"`
				Updated  string                 `json:"updated"`
				Status   *struct{ Name string } `json:"status"`
				Priority *struct{ Name string } `json:"priority"`
				Assignee *struct {
					DisplayName string `json:"displayName"`
					AccountID   string `json:"accountId"`
				} `json:"assignee"`
			} `json:"fields"`
		} `json:"issues"`
		IsLast *bool `json:"isLast"`
	}
	if json.Unmarshal(data, &page) != nil {
		return nil, false, &UpstreamError{Status: 200}
	}
	issues := make([]IssueSummary, 0, len(page.Issues))
	for _, issue := range page.Issues[:min(len(page.Issues), limit)] {
		item := IssueSummary{ID: issue.ID, Key: issue.Key, Summary: issue.Fields.Summary, Updated: issue.Fields.Updated}
		if issue.Fields.Status != nil {
			item.Status = issue.Fields.Status.Name
		}
		if issue.Fields.Priority != nil {
			item.Priority = issue.Fields.Priority.Name
		}
		if issue.Fields.Assignee != nil {
			item.Assignee, item.AssigneeAccountID = issue.Fields.Assignee.DisplayName, issue.Fields.Assignee.AccountID
		}
		issues = append(issues, item)
	}
	more := len(page.Issues) > limit || (page.IsLast != nil && !*page.IsLast)
	return issues, more, nil
}
