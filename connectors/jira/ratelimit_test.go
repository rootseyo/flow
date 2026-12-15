package jira

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

type canned struct {
	status int
	header http.Header
}

func (c canned) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: c.status, Header: c.header, Body: io.NopCloser(strings.NewReader("{}"))}, nil
}

// TestRateLimitHeaders follows https://developer.atlassian.com/cloud/jira/platform/rate-limiting/.
func TestRateLimitHeaders(t *testing.T) {
	config := Config{AuthType: APIToken, Site: "https://demo.atlassian.net", Email: "jira@example.test"}
	call := func(ctx context.Context, status int, header map[string]string) error {
		h := http.Header{}
		for k, v := range header {
			h.Set(k, v)
		}
		_, err := NewClient(canned{status, h}).call(ctx, config, StaticAuth{Config: config, Token: "x"}, "GET", "/rest/api/3/myself", nil, false)
		return err
	}
	limit := func(err error) connector.RateLimitError {
		t.Helper()
		var limited connector.RateLimitError
		if !errors.As(err, &limited) || limited.Class() != connector.ErrRateLimited {
			t.Fatalf("not a rate limit: %v", err)
		}
		return limited
	}
	reset := time.Now().Add(40 * time.Minute).UTC().Truncate(time.Second)
	for _, c := range []struct {
		name   string
		header map[string]string
		reason string
		pauses bool
		wait   time.Duration
	}{
		{"global quota", map[string]string{"Retry-After": "1847", "RateLimit-Reason": "jira-quota-global-based"}, ReasonQuotaGlobal, true, 1847 * time.Second},
		{"tenant quota, reset only", map[string]string{"RateLimit-Reason": "jira-quota-tenant-based", "X-RateLimit-Reset": reset.Format(time.RFC3339)}, ReasonQuotaTenant, true, 40 * time.Minute},
		{"burst", map[string]string{"Retry-After": "1", "RateLimit-Reason": "jira-burst-based"}, ReasonBurst, false, time.Second},
		{"per issue", map[string]string{"Retry-After": "2", "RateLimit-Reason": "jira-per-issue-on-write"}, ReasonPerIssue, false, 2 * time.Second},
		{"unknown reason", map[string]string{"Retry-After": "5", "RateLimit-Reason": "<script>"}, "", true, 5 * time.Second},
		{"no headers", nil, "", true, 0},
		{"bad reset", map[string]string{"X-RateLimit-Reset": "soon"}, "", true, 0},
	} {
		got := limit(call(context.Background(), 429, c.header))
		wait := got.RetryAfter()
		if got.RateLimitReason() != c.reason || got.PausesConnection() != c.pauses || wait > c.wait || wait < c.wait-2*time.Second {
			t.Errorf("%s: reason %q pauses %v wait %v", c.name, got.RateLimitReason(), got.PausesConnection(), wait)
		}
	}
	// Reasons are read only from 429 responses.
	var upstream *UpstreamError
	if err := call(context.Background(), 503, map[string]string{"Retry-After": "3", "RateLimit-Reason": "jira-burst-based"}); !errors.As(err, &upstream) || upstream.Reason != "" || upstream.RetryAfter() != 3*time.Second {
		t.Fatalf("503: %+v", upstream)
	}

	// X-RateLimit-NearLimit reaches the run's feedback, on success and failure.
	for _, status := range []int{200, 429} {
		ctx, feedback := connector.WithFeedback(context.Background())
		call(ctx, status, map[string]string{"X-RateLimit-NearLimit": "true"})
		if !feedback.NearLimit() {
			t.Fatalf("near limit not reported for %d", status)
		}
	}
	ctx, feedback := connector.WithFeedback(context.Background())
	call(ctx, 200, map[string]string{"X-RateLimit-NearLimit": "false"})
	if feedback.NearLimit() {
		t.Fatal("false must not report near limit")
	}
	if call(context.Background(), 200, map[string]string{"X-RateLimit-NearLimit": "true"}) != nil {
		t.Fatal("a context without feedback must work")
	}
}
