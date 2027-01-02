package jira

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCreateIssueOnceAndReconcile(t *testing.T) {
	config := Config{AuthType: OAuthAuthorizationCode, Site: "https://acme.atlassian.net", CloudID: "4af75a2c-00c3-4f2c-a627-2514fcb6cfa1"}
	auth := StaticAuth{Config: config, Token: "t"}

	var gotBody map[string]any
	client := NewClient(searchTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, "/issue") {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		if err := json.NewDecoder(req.Body).Decode(&gotBody); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 201, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"10042","key":"DEV-42"}`))}, nil
	}))

	fields := map[string]json.RawMessage{
		"project":   json.RawMessage(`{"key":"DEV"}`),
		"summary":   json.RawMessage(`"Disk full"`),
		"issuetype": json.RawMessage(`{"name":"Task"}`),
	}
	created, err := client.CreateIssueOnce(context.Background(), config, auth, fields, "idem-123")
	if err != nil {
		t.Fatal(err)
	}
	if created.ID != "10042" || created.Key != "DEV-42" {
		t.Fatalf("unexpected created issue: %+v", created)
	}
	props, _ := gotBody["properties"].([]any)
	if len(props) != 1 {
		t.Fatalf("expected 1 idempotency property, got %#v", gotBody["properties"])
	}
	prop, _ := props[0].(map[string]any)
	val, _ := prop["value"].(map[string]any)
	if prop["key"] != IdempotencyProperty || val["idempotencyKey"] != "idem-123" {
		t.Fatalf("unexpected property payload: %#v", prop)
	}

	// Empty fields and status field are rejected before sending.
	if _, err := client.CreateIssueOnce(context.Background(), config, auth, nil, "k"); !errors.Is(err, ErrInput("missing_fields")) {
		t.Fatalf("expected missing_fields, got %v", err)
	}
	if _, err := client.CreateIssueOnce(context.Background(), config, auth, map[string]json.RawMessage{"status": json.RawMessage(`{"name":"Done"}`)}, "k"); !errors.Is(err, ErrInput("use_transition")) {
		t.Fatalf("expected use_transition, got %v", err)
	}

	// Server error on mutating POST is marked Uncertain so reconciliation runs.
	failClient := NewClient(searchTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 500, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}))
	_, err = failClient.CreateIssueOnce(context.Background(), config, auth, fields, "idem-123")
	var upstream *UpstreamError
	if !errors.As(err, &upstream) || !upstream.Uncertain {
		t.Fatalf("expected uncertain upstream error, got %v", err)
	}

	// Reconciliation searches recent project issues with the property key.
	var searchBody map[string]any
	findClient := NewClient(searchTransport(func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/search/jql") {
			t.Fatalf("unexpected search path: %s", req.URL.Path)
		}
		if err := json.NewDecoder(req.Body).Decode(&searchBody); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(
			`{"isLast":true,"issues":[{"id":"10041","key":"DEV-41","properties":{"brightflow.action":{"idempotencyKey":"other"}}},{"id":"10042","key":"DEV-42","properties":{"brightflow.action":{"idempotencyKey":"idem-123"}}}]}`,
		))}, nil
	}))
	found, ok, err := findClient.FindCreatedIssue(context.Background(), config, auth, "DEV", "idem-123")
	if err != nil || !ok || found.ID != "10042" || found.Key != "DEV-42" {
		t.Fatalf("expected DEV-42 match, got %+v ok=%v err=%v", found, ok, err)
	}
	if _, ok, err := findClient.FindCreatedIssue(context.Background(), config, auth, "DEV", "missing"); err != nil || ok {
		t.Fatalf("expected no match, got ok=%v err=%v", ok, err)
	}
	if reqProps, _ := searchBody["properties"].([]any); len(reqProps) != 1 || reqProps[0] != IdempotencyProperty {
		t.Fatalf("search did not request property: %#v", searchBody)
	}
	if _, _, err := findClient.FindCreatedIssue(context.Background(), config, auth, "DEV OR 1=1", "idem-123"); !errors.Is(err, ErrInput("invalid_project_id")) {
		t.Fatalf("expected invalid_project_id, got %v", err)
	}
}
