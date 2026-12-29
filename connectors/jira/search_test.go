package jira

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type searchTransport func(*http.Request) (*http.Response, error)

func (f searchTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// The stored assignee name must stay traceable to its account (ADR 0033).
func TestSearchKeepsAssigneeAccount(t *testing.T) {
	client := NewClient(searchTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(
			`{"isLast":true,"issues":[{"id":"1","key":"DEV-1","fields":{"summary":"S","updated":"u","assignee":{"accountId":"5b10ac8d82e05b22cc7d4ef5","displayName":"Kim Minji"}}},{"id":"2","key":"DEV-2","fields":{"assignee":null}}]}`))}, nil
	}))
	config := Config{AuthType: OAuthAuthorizationCode, Site: "https://acme.atlassian.net", CloudID: "4af75a2c-00c3-4f2c-a627-2514fcb6cfa1"}
	issues, _, err := client.SearchIssues(context.Background(), config, StaticAuth{Config: config, Token: "t"}, "project = DEV", 10)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(issues)
	if got := string(data); !strings.Contains(got, `"assignee":"Kim Minji","assigneeAccountId":"5b10ac8d82e05b22cc7d4ef5"`) || !strings.Contains(got, `"assignee":"","assigneeAccountId":""`) {
		t.Fatal(got)
	}
}
