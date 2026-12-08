package integrations

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/httprequest"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
)

func actionError(t *testing.T, err error) *workflow.ActionError {
	t.Helper()
	var action *workflow.ActionError
	if !errors.As(err, &action) {
		t.Fatalf("not an action error: %v", err)
	}
	return action
}

func TestHTTPOutcome(t *testing.T) {
	get := httpCall{retryable: true, failOn: true}
	post := httpCall{retryable: false, failOn: true}
	response := func(status int, headers map[string]string) httprequest.Response {
		return httprequest.Response{Status: status, Headers: headers}
	}
	if out, err := get.outcome(response(302, nil)); err != nil || out.(map[string]any)["status"] != 302 {
		t.Fatalf("redirect responses are results: %v %v", out, err)
	}
	if e := actionError(t, func() error { _, err := get.outcome(response(429, map[string]string{"retry-after": "7"})); return err }()); e.RetryAfter != 7*time.Second || e.Permanent {
		t.Fatalf("429 on GET: %+v", e)
	}
	if e := actionError(t, func() error { _, err := get.outcome(response(503, nil)); return err }()); e.Permanent || e.Code != "http_unavailable" {
		t.Fatalf("503 on GET: %+v", e)
	}
	for status, code := range map[int]string{503: "http_server_error", 429: "http_rate_limited", 401: "http_access_denied", 404: "http_resource_not_found", 422: "http_request_rejected"} {
		_, err := post.outcome(response(status, nil))
		if e := actionError(t, err); !e.Permanent || e.Code != code || e.Detail == nil {
			t.Fatalf("%d on POST: %+v", status, e)
		}
	}
	lenient := httpCall{failOn: false}
	if _, err := lenient.outcome(response(500, nil)); err != nil {
		t.Fatal(err)
	}
	if e := actionError(t, httpError(post, &httprequest.SendError{Sent: true})); !e.Permanent || e.Code != "http_write_uncertain" {
		t.Fatalf("sent POST: %+v", e)
	}
	if e := actionError(t, httpError(post, &httprequest.SendError{})); !e.Permanent || e.Code != "http_unreachable" {
		t.Fatalf("unsent POST: %+v", e)
	}
	if e := actionError(t, httpError(get, &httprequest.SendError{Sent: true})); e.Permanent {
		t.Fatalf("GET is retried: %+v", e)
	}
}

func TestHTTPReconcile(t *testing.T) {
	ctx := context.Background()
	call := func(params map[string]any) workflow.ActionCall {
		return workflow.ActionCall{IdempotencyKey: "bf:e:n", Params: params, Attempt: 2}
	}
	if _, applied, err := (httpRequest{}).Reconcile(ctx, call(map[string]any{"method": "PUT"})); applied || err != nil {
		t.Fatalf("PUT is sent again: %v %v", applied, err)
	}
	if _, _, err := (httpRequest{}).Reconcile(ctx, call(map[string]any{"method": "POST", "sendIdempotencyKey": true})); err != nil {
		t.Fatalf("POST with a key is sent again: %v", err)
	}
	_, _, err := (httpRequest{}).Reconcile(ctx, call(map[string]any{"method": "POST"}))
	if e := actionError(t, err); !e.Permanent || e.Code != "http_write_uncertain" {
		t.Fatalf("POST without a key: %+v", e)
	}
	c, _ := newHTTPCall(call(map[string]any{"method": "PATCH", "sendIdempotencyKey": true, "timeoutSeconds": float64(5)}))
	if c.request.IdempotencyKey != "bf:e:n" || c.request.Timeout != 5*time.Second || !c.retryable {
		t.Fatalf("call: %+v", c)
	}
	if _, err := newHTTPCall(call(map[string]any{"headers": "X: y"})); actionError(t, err).Code != "http_headers_must_be_a_map" {
		t.Fatal("headers must be a map")
	}
}
