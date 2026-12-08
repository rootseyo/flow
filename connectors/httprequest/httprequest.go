// Package httprequest sends general HTTPS requests for the http.request
// workflow node and holds the "http" connection type (a base URL and an
// authentication header stored encrypted like other connection secrets).
//
// Requests use the transport shared with the Atlassian connectors: only public
// addresses on port 443 are dialled directly, TLS is always verified, the
// corporate proxy and extra CAs apply, and redirects are never followed.
package httprequest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/BrightNetworks-kr/B-Flow/connectors/internal/rest"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

const Type = "http"

// Authentication schemes of an http connection.
const (
	AuthBearer = "http_bearer"
	AuthBasic  = "http_basic"
	AuthHeader = "http_header"
)

// Limits of a single request.
const (
	DefaultTimeout     = 15 * time.Second
	MaxTimeout         = 60 * time.Second
	DefaultMaxResponse = 32 << 10
	MinMaxResponse     = 1 << 10
	// MaxMaxResponse keeps the node output below the engine's 64 KiB limit.
	MaxMaxResponse  = 48 << 10
	maxRequestBody  = 256 << 10
	maxHeaders      = 32
	maxHeaderValue  = 4096
	maxQueryParams  = 64
	maxURLLength    = 4096
	maxOutputHeader = 1024
	maxOutHeaders   = 48
	maxSecret       = 4096
)

// IdempotencyHeader is sent when a node opts in, so that servers which support
// it can discard a repeated POST or PATCH.
const IdempotencyHeader = "Idempotency-Key"

var Methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead}

func Descriptor() connector.Descriptor {
	return connector.Descriptor{
		Type: Type,
		Name: "HTTP",
		AuthMethods: []connector.AuthMethod{
			{Type: AuthBearer, Support: connector.Supported, Note: "Authorization: Bearer token for a service the customer controls."},
			{Type: AuthBasic, Support: connector.Supported, Note: "HTTP Basic authentication."},
			{Type: AuthHeader, Support: connector.Supported, Note: "A custom header such as X-API-Key."},
		},
		Capabilities: []connector.Capability{connector.CapAuthentication, connector.CapConnectionTest, connector.CapWriteActions},
		EventTypes:   []connector.EventType{},
	}
}

var headerToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,128}$")

// reserved headers are managed by the transport.
var reserved = map[string]bool{
	"host": true, "content-length": true, "transfer-encoding": true, "connection": true, "upgrade": true,
	"te": true, "trailer": true, "keep-alive": true, "expect": true, "proxy-connection": true,
}

// secretHeaders carry credentials and must come from a connection, so that
// they are stored encrypted rather than in the workflow definition.
var secretHeaders = map[string]bool{"authorization": true, "proxy-authorization": true, "cookie": true}

// blockedHost reports Atlassian hosts. Jira and Confluence are reached through
// their connectors, which use Atlassian's documented authentication; a generic
// request must not become a way to send Atlassian API tokens
// (docs/compliance/atlassian.md item 3).
func blockedHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, domain := range []string{"atlassian.net", "atlassian.com", "jira.com", "atlassian-dev.net"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// checkURL accepts https URLs on port 443 without credentials or fragments.
func checkURL(u *url.URL) error {
	if u.Scheme != "https" || u.Host == "" || u.Opaque != "" {
		return rest.InputError("http_invalid_url")
	}
	if u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return rest.InputError("http_invalid_url")
	}
	if blockedHost(u.Hostname()) {
		return rest.InputError("http_host_not_allowed")
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return rest.InputError("http_invalid_url")
		}
	}
	return nil
}

// ValidBaseURL normalises a connection's base URL: https, port 443, an
// optional path prefix and no query.
func ValidBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 500 || u.RawQuery != "" || u.ForceQuery {
		return "", rest.InputError("http_invalid_base_url")
	}
	if err := checkURL(u); err != nil {
		if err.Error() == "http_host_not_allowed" {
			return "", err
		}
		return "", rest.InputError("http_invalid_base_url")
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// ValidHeaderName checks a custom authentication header name.
func ValidHeaderName(name string) bool {
	lower := strings.ToLower(name)
	return headerToken.MatchString(name) && !reserved[lower] && !strings.HasPrefix(lower, "proxy-") && lower != "cookie"
}

// ValidSecret checks a token, password or header value.
func ValidSecret(secret string) bool {
	if secret == "" || len(secret) > maxSecret || !utf8.ValidString(secret) {
		return false
	}
	for _, r := range secret {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// ValidUsername checks a Basic authentication user name.
func ValidUsername(name string) bool {
	return name != "" && len(name) <= 200 && ValidSecret(name) && !strings.Contains(name, ":")
}

// Auth authorizes requests of an http connection.
type Auth struct {
	Scheme   string
	Username string
	Header   string
	Secret   string
}

func (a Auth) Authorize(_ context.Context, req *http.Request) error {
	switch a.Scheme {
	case AuthBearer:
		req.Header.Set("Authorization", "Bearer "+a.Secret)
	case AuthBasic:
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(a.Username+":"+a.Secret)))
	case AuthHeader:
		req.Header.Set(a.Header, a.Secret)
	default:
		return rest.InputError("invalid_connection_auth")
	}
	return nil
}

func (Auth) Invalidate(context.Context) error { return nil }

// Request is one call. Values come from evaluated node configuration.
type Request struct {
	Method  string
	URL     string
	Headers map[string]any
	Query   map[string]any
	// Body is sent as JSON when BodyType is json, or must be a string for text.
	Body           any
	HasBody        bool
	BodyType       string
	Timeout        time.Duration
	MaxResponse    int
	IdempotencyKey string
}

// Response is the node output.
type Response struct {
	Status    int               `json:"status"`
	OK        bool              `json:"ok"`
	Headers   map[string]string `json:"headers"`
	Body      any               `json:"body"`
	Truncated bool              `json:"truncated"`
}

// Map converts the response into the node output.
func (r Response) Map() map[string]any {
	return map[string]any{"status": r.Status, "ok": r.OK, "headers": r.Headers, "body": r.Body, "truncated": r.Truncated}
}

// SendError is a request that got no response. Sent reports whether the
// request may have reached the server.
type SendError struct {
	Sent    bool
	Timeout bool
}

func (e *SendError) Error() string {
	if e.Sent {
		return "http request sent without a response"
	}
	return "http request could not be sent"
}
func (e *SendError) Class() connector.ErrorClass { return connector.ErrUnreachable }
func (e *SendError) RetryAfter() time.Duration   { return 0 }

// Client sends requests over a shared, SSRF-restricted transport.
type Client struct{ http *http.Client }

// New uses the transport of client (normally the Jira client's), never
// follows redirects and leaves time limits to each request.
func New(client *http.Client) *Client {
	return &Client{http: &http.Client{
		Transport:     client.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Target resolves the request URL. With a connection base, the URL may be a
// path relative to it (or empty) and an absolute URL must stay below it.
func Target(base, raw string, query map[string]any) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > maxURLLength {
		return nil, rest.InputError("http_invalid_url")
	}
	var u *url.URL
	var err error
	if base != "" && !strings.Contains(raw, "://") {
		joined := base
		if raw != "" {
			joined = base + "/" + strings.TrimLeft(raw, "/")
		}
		u, err = url.Parse(joined)
	} else {
		u, err = url.Parse(raw)
	}
	if err != nil {
		return nil, rest.InputError("http_invalid_url")
	}
	if err := checkURL(u); err != nil {
		return nil, err
	}
	if base != "" {
		b, _ := url.Parse(base)
		if !strings.EqualFold(u.Host, b.Host) || (u.Path != b.Path && !strings.HasPrefix(u.Path, b.Path+"/")) {
			return nil, rest.InputError("http_url_outside_connection")
		}
	}
	if len(query) > maxQueryParams {
		return nil, rest.InputError("http_invalid_query")
	}
	if len(query) > 0 {
		values := u.Query()
		for _, key := range sortedKeys(query) {
			list, ok := query[key].([]any)
			if !ok {
				list = []any{query[key]}
			}
			for _, item := range list {
				text, ok := scalar(item)
				if !ok || key == "" {
					return nil, rest.InputError("http_invalid_query")
				}
				values.Add(key, text)
			}
		}
		u.RawQuery = values.Encode()
	}
	if len(u.String()) > maxURLLength {
		return nil, rest.InputError("http_invalid_url")
	}
	return u, nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func scalar(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case bool:
		return fmt.Sprint(v), true
	case int, int64, float64, json.Number, uint64:
		return fmt.Sprint(v), true
	}
	return "", false
}

// Build validates the request and returns it ready to send.
func Build(ctx context.Context, base string, r Request) (*http.Request, error) {
	method := strings.ToUpper(r.Method)
	if method == "" {
		method = http.MethodGet
	}
	allowed := false
	for _, m := range Methods {
		allowed = allowed || m == method
	}
	if !allowed {
		return nil, rest.InputError("http_invalid_method")
	}
	target, err := Target(base, r.URL, r.Query)
	if err != nil {
		return nil, err
	}
	var payload []byte
	contentType := ""
	if r.HasBody && r.Body != nil {
		if method == http.MethodGet || method == http.MethodHead {
			return nil, rest.InputError("http_body_not_allowed")
		}
		switch r.BodyType {
		case "", "json":
			if payload, err = json.Marshal(r.Body); err != nil {
				return nil, rest.InputError("http_invalid_body")
			}
			contentType = "application/json"
		case "text":
			text, ok := r.Body.(string)
			if !ok {
				return nil, rest.InputError("http_body_must_be_text")
			}
			payload, contentType = []byte(text), "text/plain; charset=utf-8"
		default:
			return nil, rest.InputError("http_invalid_body")
		}
		if len(payload) > maxRequestBody {
			return nil, rest.InputError("http_body_too_large")
		}
	}
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return nil, rest.InputError("http_invalid_url")
	}
	if len(r.Headers) > maxHeaders {
		return nil, rest.InputError("http_invalid_header")
	}
	for _, name := range sortedKeys(r.Headers) {
		lower := strings.ToLower(name)
		if secretHeaders[lower] {
			return nil, rest.InputError("http_secret_header_requires_connection")
		}
		value, ok := scalar(r.Headers[name])
		if !ok || !headerToken.MatchString(name) || reserved[lower] || strings.HasPrefix(lower, "proxy-") ||
			len(value) > maxHeaderValue || strings.ContainsAny(value, "\r\n\x00") {
			return nil, rest.InputError("http_invalid_header")
		}
		req.Header.Set(name, value)
	}
	if contentType != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", contentType)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json, text/plain;q=0.9, */*;q=0.5")
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "BrightFlow")
	}
	if r.IdempotencyKey != "" {
		req.Header.Set(IdempotencyHeader, r.IdempotencyKey)
	}
	// A body is never replayed by the transport.
	req.GetBody = nil
	return req, nil
}

// Do sends the request. auth may be nil; base is the connection's base URL or empty.
func (c *Client) Do(ctx context.Context, auth connector.AuthProvider, base string, r Request) (Response, error) {
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	timeout = min(timeout, MaxTimeout)
	limit := r.MaxResponse
	if limit <= 0 {
		limit = DefaultMaxResponse
	}
	limit = min(max(limit, MinMaxResponse), MaxMaxResponse)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var wrote atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { wrote.Store(true) }})
	req, err := Build(ctx, base, r)
	if err != nil {
		return Response{}, err
	}
	if auth != nil {
		if err := auth.Authorize(ctx, req); err != nil {
			return Response{}, err
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var timeoutErr net.Error
		return Response{}, &SendError{Sent: wrote.Load(), Timeout: errors.As(err, &timeoutErr) && timeoutErr.Timeout()}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return Response{}, &SendError{Sent: true}
	}
	out := Response{Status: resp.StatusCode, OK: resp.StatusCode >= 200 && resp.StatusCode < 300, Headers: headers(resp.Header)}
	if len(data) > limit {
		data, out.Truncated = data[:limit], true
	}
	out.Body = body(resp.Header.Get("Content-Type"), data, out.Truncated)
	return out, nil
}

// headers lowercases names, joins repeated values and drops cookies.
func headers(h http.Header) map[string]string {
	out := map[string]string{}
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		lower := strings.ToLower(name)
		if lower == "set-cookie" || len(out) >= maxOutHeaders {
			continue
		}
		value := strings.Join(h[name], ", ")
		if len(value) > maxOutputHeader {
			value = strings.ToValidUTF8(value[:maxOutputHeader], "")
		}
		out[lower] = value
	}
	return out
}

// body decodes JSON responses and returns other content as text.
func body(contentType string, data []byte, truncated bool) any {
	if len(data) == 0 {
		return ""
	}
	media, _, _ := mime.ParseMediaType(contentType)
	if !truncated && (media == "application/json" || strings.HasSuffix(media, "+json")) {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var value any
		if decoder.Decode(&value) == nil && !decoder.More() {
			return value
		}
	}
	return strings.ToValidUTF8(string(data), "�")
}

// Retryable reports whether repeating a request cannot apply its effect twice.
func Retryable(method string, idempotencyKey bool) bool {
	switch strings.ToUpper(method) {
	case "", http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		return true
	}
	return idempotencyKey
}

// Test sends GET to the base URL. Any response other than 401/403 shows the
// host is reachable and accepts the credential.
func (c *Client) Test(ctx context.Context, auth connector.AuthProvider, base string) (connector.Identity, error) {
	resp, err := c.Do(ctx, auth, base, Request{Method: http.MethodGet, Timeout: 10 * time.Second, MaxResponse: MinMaxResponse})
	if err != nil {
		return connector.Identity{}, err
	}
	if resp.Status == 401 || resp.Status == 403 || resp.Status == 429 || resp.Status >= 500 {
		return connector.Identity{}, &rest.Error{Status: resp.Status, RetryAfterValue: resp.Headers["retry-after"]}
	}
	u, _ := url.Parse(base)
	return connector.Identity{AccountID: u.Host, DisplayName: u.Host}, nil
}
