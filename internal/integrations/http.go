package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/httprequest"
	"github.com/BrightNetworks-kr/B-Flow/internal/usage"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

// HTTPRequest is the general HTTPS request node (ADR 0021).
const HTTPRequest = "http.request"

// HTTPRequestSchema is the configuration of http.request. url, headers,
// query and body are CEL expressions; the rest is static.
var HTTPRequestSchema = func() json.RawMessage {
	connection := ConnectionProperty(httprequest.Type)
	doc, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"method", "url"},
		"properties": map[string]any{
			"connectionId":       connection,
			"method":             map[string]any{"type": "string", "enum": httprequest.Methods, "default": http.MethodGet},
			"url":                expression(""),
			"query":              expression(""),
			"headers":            expression(""),
			"bodyType":           map[string]any{"type": "string", "enum": []string{"json", "text"}, "default": "json"},
			"body":               expression(""),
			"timeoutSeconds":     map[string]any{"type": "integer", "minimum": 1, "maximum": int(httprequest.MaxTimeout / time.Second), "default": int(httprequest.DefaultTimeout / time.Second)},
			"maxResponseBytes":   map[string]any{"type": "integer", "minimum": httprequest.MinMaxResponse, "maximum": httprequest.MaxMaxResponse, "default": httprequest.DefaultMaxResponse},
			"failOnHttpError":    map[string]any{"type": "boolean", "default": true},
			"sendIdempotencyKey": map[string]any{"type": "boolean", "default": false},
		},
	})
	return doc
}()

func registerHTTPAction() {
	workflow.Register(workflow.Extension{
		Type: HTTPRequest, Schema: HTTPRequestSchema, Action: httpRequest{},
		Expressions: []string{"url", "query", "headers", "body"},
	})
}

func number(value any, fallback int) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return fallback
}

func flag(call workflow.ActionCall, key string, fallback bool) bool {
	if v, ok := call.Params[key].(bool); ok {
		return v
	}
	return fallback
}

func object(call workflow.ActionCall, key, code string) (map[string]any, error) {
	raw, ok := call.Params[key]
	if !ok || raw == nil {
		return nil, nil
	}
	value, ok := raw.(map[string]any)
	if !ok {
		return nil, &workflow.ActionError{Code: code, Permanent: true}
	}
	return value, nil
}

// httpCall is a node's request and whether repeating it is safe.
type httpCall struct {
	request   httprequest.Request
	retryable bool
	failOn    bool
}

func newHTTPCall(call workflow.ActionCall) (httpCall, error) {
	method := strings.ToUpper(text(call, "method"))
	if method == "" {
		method = http.MethodGet
	}
	headers, err := object(call, "headers", "http_headers_must_be_a_map")
	if err != nil {
		return httpCall{}, err
	}
	query, err := object(call, "query", "http_query_must_be_a_map")
	if err != nil {
		return httpCall{}, err
	}
	body, hasBody := call.Params["body"]
	idempotency := flag(call, "sendIdempotencyKey", false)
	request := httprequest.Request{
		Method: method, URL: text(call, "url"), Headers: headers, Query: query, Body: body, HasBody: hasBody,
		BodyType:    text(call, "bodyType"),
		Timeout:     time.Duration(number(call.Params["timeoutSeconds"], 0)) * time.Second,
		MaxResponse: number(call.Params["maxResponseBytes"], 0),
	}
	if idempotency {
		request.IdempotencyKey = call.IdempotencyKey
	}
	return httpCall{request: request, retryable: httprequest.Retryable(method, idempotency), failOn: flag(call, "failOnHttpError", true)}, nil
}

// httpRequest sends one HTTPS request. GET, HEAD, PUT and DELETE (and POST or
// PATCH with an idempotency key) are retried after transient failures; other
// requests are never repeated, and a failure after sending ends the node with
// http_write_uncertain for a person to check.
type httpRequest struct{}

func (httpRequest) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	c, err := newHTTPCall(call)
	if err != nil {
		return nil, err
	}
	d := deps.Load()
	if d == nil {
		return nil, &workflow.ActionError{Code: "connections_disabled", Permanent: true}
	}
	base := ""
	var auth connector.AuthProvider
	var t target
	if id := text(call, "connectionId"); id != "" {
		if t, err = resolveConnection(ctx, call, httprequest.Type); err != nil {
			var action *workflow.ActionError
			if !c.retryable && errors.As(err, &action) {
				// A later attempt could not tell this from a request that
				// was sent, so a request that must not repeat ends here.
				return nil, &workflow.ActionError{Code: action.Code, Permanent: true}
			}
			return nil, err
		}
		base, auth = t.rt.Config.Site, t.rt.Auth
	}
	started := time.Now()
	response, err := d.connections.HTTPRequest().Do(ctx, auth, base, c.request)
	if t.deps != nil {
		t.deps.connections.Observe(ctx, t.rt.ID, usage.Action, started, health(response, err))
	}
	if err != nil {
		return nil, httpError(c, err)
	}
	return c.outcome(response)
}

// health is the error that describes the connection, not the request: a 404
// or validation error says nothing about the credential or the host.
func health(response httprequest.Response, err error) error {
	var send *httprequest.SendError
	switch {
	case errors.As(err, &send):
		return err
	case err != nil:
		return nil
	case response.Status == 401 || response.Status == 403 || response.Status == 429 || response.Status >= 500:
		return &httpStatus{status: response.Status, retryAfter: response.Headers["retry-after"]}
	}
	return nil
}

type httpStatus struct {
	status     int
	retryAfter string
}

func (e *httpStatus) Error() string { return "http status" }
func (e *httpStatus) Class() connector.ErrorClass {
	switch {
	case e.status == 401:
		return connector.ErrAuthentication
	case e.status == 403:
		return connector.ErrPermission
	case e.status == 429:
		return connector.ErrRateLimited
	}
	return connector.ErrRemote
}
func (e *httpStatus) RetryAfter() time.Duration {
	return retryAfterValue(e.retryAfter)
}

func retryAfterValue(value string) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := time.ParseDuration(strings.TrimSpace(value) + "s"); err == nil && seconds >= 0 {
		return min(seconds, time.Hour)
	}
	if date, err := http.ParseTime(value); err == nil {
		return min(max(time.Until(date), 0), time.Hour)
	}
	return 0
}

func httpError(c httpCall, err error) error {
	var input interface{ InputCode() string }
	if errors.As(err, &input) {
		return &workflow.ActionError{Code: input.InputCode(), Permanent: true}
	}
	var send *httprequest.SendError
	if errors.As(err, &send) {
		switch {
		case c.retryable:
			return &workflow.ActionError{Code: "http_unavailable"}
		case send.Sent:
			return &workflow.ActionError{Code: "http_write_uncertain", Permanent: true}
		default:
			return &workflow.ActionError{Code: "http_unreachable", Permanent: true}
		}
	}
	return err
}

// outcome turns a response into the node result.
func (c httpCall) outcome(response httprequest.Response) (any, error) {
	out := response.Map()
	status := response.Status
	if !c.failOn || (status >= 200 && status < 400) {
		return out, nil
	}
	fail := func(code string) error { return &workflow.ActionError{Code: code, Permanent: true, Detail: out} }
	switch {
	case status == 429 && c.retryable:
		wait := retryAfterValue(response.Headers["retry-after"])
		if wait <= 0 {
			wait = 30 * time.Second
		}
		return nil, &workflow.ActionError{Code: "http_rate_limited", RetryAfter: wait}
	case (status >= 500 || status == 408) && c.retryable:
		return nil, &workflow.ActionError{Code: "http_unavailable"}
	case status == 429:
		return nil, fail("http_rate_limited")
	case status >= 500:
		return nil, fail("http_server_error")
	case status == 401 || status == 403:
		return nil, fail("http_access_denied")
	case status == 404:
		return nil, fail("http_resource_not_found")
	default:
		return nil, fail("http_request_rejected")
	}
}

// Reconcile cannot look up the effect of an arbitrary request. Retry-safe
// requests are simply sent again; others are not repeated (ADR 0021).
func (httpRequest) Reconcile(_ context.Context, call workflow.ActionCall) (any, bool, error) {
	c, err := newHTTPCall(call)
	if err != nil {
		return nil, false, err
	}
	if c.retryable {
		return nil, false, nil
	}
	return nil, false, &workflow.ActionError{Code: "http_write_uncertain", Permanent: true}
}
