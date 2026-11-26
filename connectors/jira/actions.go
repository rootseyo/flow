package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

// IdempotencyProperty is the comment property that carries BrightFlow's
// idempotency key, so an uncertain write can be found again.
const IdempotencyProperty = "brightflow.action"

// IssueVersion identifies an issue and its current version.
type IssueVersion struct {
	ID      string
	Key     string
	Updated time.Time
	Status  struct{ ID, Name string }
}

// Version reads an issue's identity, last update time and status.
func (c *Client) Version(ctx context.Context, config Config, auth connector.AuthProvider, issue string) (IssueVersion, error) {
	if len(issue) > 100 || !issueID.MatchString(issue) {
		return IssueVersion{}, ErrInput("invalid_issue")
	}
	data, err := c.call(ctx, config, auth, http.MethodGet, "/issue/"+issue+"?fields=updated,status", nil, false)
	if err != nil {
		return IssueVersion{}, err
	}
	var body struct {
		ID     string `json:"id"`
		Key    string `json:"key"`
		Fields struct {
			Updated string `json:"updated"`
			Status  struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"status"`
		} `json:"fields"`
	}
	if json.Unmarshal(data, &body) != nil || body.ID == "" {
		return IssueVersion{}, &UpstreamError{Status: 200}
	}
	version := IssueVersion{ID: body.ID, Key: body.Key}
	version.Status.ID, version.Status.Name = body.Fields.Status.ID, body.Fields.Status.Name
	if version.Updated, err = ParseTime(body.Fields.Updated); err != nil {
		return IssueVersion{}, &UpstreamError{Status: 200}
	}
	return version, nil
}

// AtStatus reports whether the issue's status matches a target given by ID or name.
func (v IssueVersion) AtStatus(target string) bool {
	return v.Status.ID == target || strings.EqualFold(v.Status.Name, target)
}

// CommentOnce adds a comment tagged with the idempotency key.
func (c *Client) CommentOnce(ctx context.Context, config Config, auth connector.AuthProvider, issue, text, key string) (string, error) {
	if len(issue) > 100 || !issueID.MatchString(issue) {
		return "", ErrInput("invalid_issue")
	}
	if strings.TrimSpace(text) == "" || len(text) > 16000 {
		return "", ErrInput("invalid_comment")
	}
	data, err := c.call(ctx, config, auth, http.MethodPost, "/issue/"+issue+"/comment", map[string]any{
		"body":       commentBody(config, text),
		"properties": []map[string]any{{"key": IdempotencyProperty, "value": map[string]string{"idempotencyKey": key}}},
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

// FindComment looks for a comment written with the idempotency key among the issue's recent comments.
func (c *Client) FindComment(ctx context.Context, config Config, auth connector.AuthProvider, issue, key string) (string, bool, error) {
	query := url.Values{"expand": {"properties"}, "orderBy": {"-created"}, "maxResults": {"100"}}
	data, err := c.call(ctx, config, auth, http.MethodGet, "/issue/"+issue+"/comment?"+query.Encode(), nil, false)
	if err != nil {
		return "", false, err
	}
	var page struct {
		Comments []struct {
			ID         string `json:"id"`
			Properties []struct {
				Key   string `json:"key"`
				Value struct {
					IdempotencyKey string `json:"idempotencyKey"`
				} `json:"value"`
			} `json:"properties"`
		} `json:"comments"`
	}
	if json.Unmarshal(data, &page) != nil {
		return "", false, &UpstreamError{Status: 200}
	}
	for _, comment := range page.Comments {
		for _, property := range comment.Properties {
			if property.Key == IdempotencyProperty && property.Value.IdempotencyKey == key {
				return comment.ID, true, nil
			}
		}
	}
	return "", false, nil
}
