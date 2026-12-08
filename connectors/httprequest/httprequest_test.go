package httprequest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BrightNetworks-kr/B-Flow/connectors/internal/rest"
	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
)

// testClient sends every request to server while keeping the URL's host name,
// which the test certificate covers (example.com).
func testClient(server *httptest.Server) *Client {
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return New(&http.Client{Transport: transport})
}

func code(err error) string {
	var input rest.InputError
	if errors.As(err, &input) {
		return string(input)
	}
	return ""
}

func TestTarget(t *testing.T) {
	cases := []struct{ base, url, want, err string }{
		{"", "https://example.com/a?x=1", "https://example.com/a?q=v&x=1", ""},
		{"", "/relative", "", "http_invalid_url"},
		{"", "http://example.com/", "", "http_invalid_url"},
		{"", "https://example.com:8443/", "", "http_invalid_url"},
		{"", "https://user:pw@example.com/", "", "http_invalid_url"},
		{"", "https://example.com/a/../b", "", "http_invalid_url"},
		{"", "https://example.com/a/%2e%2e/b", "", "http_invalid_url"},
		{"", "https://acme.atlassian.net/rest/api/3/myself", "", "http_host_not_allowed"},
		{"", "https://api.atlassian.com/", "", "http_host_not_allowed"},
		{"https://example.com/v1", "users", "https://example.com/v1/users?q=v", ""},
		{"https://example.com/v1", "/users", "https://example.com/v1/users?q=v", ""},
		{"https://example.com/v1", "", "https://example.com/v1?q=v", ""},
		{"https://example.com/v1", "https://example.com/v1/x", "https://example.com/v1/x?q=v", ""},
		{"https://example.com/v1", "https://example.com/v2/x", "", "http_url_outside_connection"},
		{"https://example.com/v1", "https://example.com/v10", "", "http_url_outside_connection"},
		{"https://example.com/v1", "https://evil.example/v1", "", "http_url_outside_connection"},
		{"https://example.com/v1", "../admin", "", "http_invalid_url"},
	}
	for _, c := range cases {
		u, err := Target(c.base, c.url, map[string]any{"q": "v"})
		if code(err) != c.err || (err == nil && u.String() != c.want) {
			t.Errorf("Target(%q, %q) = %v, %v; want %q, %q", c.base, c.url, u, err, c.want, c.err)
		}
	}
}

func TestValidBaseURL(t *testing.T) {
	if got, err := ValidBaseURL(" https://API.example.com/v1/ "); err != nil || got != "https://api.example.com/v1" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, bad := range []string{"", "http://example.com", "https://example.com?x=1", "https://example.com:444", "https://a.atlassian.net"} {
		if _, err := ValidBaseURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if !ValidHeaderName("X-API-Key") || ValidHeaderName("Host") || ValidHeaderName("Proxy-Authorization") || ValidHeaderName("bad header") {
		t.Fatal("header name validation")
	}
	if ValidSecret("a\nb") || !ValidSecret("p@ss w0rd!") || ValidUsername("a:b") {
		t.Fatal("secret validation")
	}
}

func TestBuildRejectsUnsafeInput(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		req  Request
		code string
	}{
		{Request{Method: "TRACE", URL: "https://example.com"}, "http_invalid_method"},
		{Request{URL: "https://example.com", Headers: map[string]any{"Authorization": "Bearer x"}}, "http_secret_header_requires_connection"},
		{Request{URL: "https://example.com", Headers: map[string]any{"cookie": "a=b"}}, "http_secret_header_requires_connection"},
		{Request{URL: "https://example.com", Headers: map[string]any{"Host": "internal"}}, "http_invalid_header"},
		{Request{URL: "https://example.com", Headers: map[string]any{"X-A": "a\r\nX-B: b"}}, "http_invalid_header"},
		{Request{URL: "https://example.com", Headers: map[string]any{"X-A": map[string]any{}}}, "http_invalid_header"},
		{Request{URL: "https://example.com", Body: "x", HasBody: true}, "http_body_not_allowed"},
		{Request{Method: "POST", URL: "https://example.com", Body: map[string]any{}, HasBody: true, BodyType: "text"}, "http_body_must_be_text"},
		{Request{Method: "POST", URL: "https://example.com", Body: strings.Repeat("x", maxRequestBody+1), HasBody: true, BodyType: "text"}, "http_body_too_large"},
		{Request{URL: "https://example.com", Query: map[string]any{"a": map[string]any{}}}, "http_invalid_query"},
	}
	for _, c := range cases {
		if _, err := Build(ctx, "", c.req); code(err) != c.code {
			t.Errorf("%+v: got %v, want %s", c.req, err, c.code)
		}
	}
}

func TestDoSendsAndDecodes(t *testing.T) {
	var seen *http.Request
	var sent string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		data, _ := io.ReadAll(r.Body)
		sent = string(data)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Add("Set-Cookie", "session=secret")
		w.Header().Add("X-Trace", "a")
		w.Header().Add("X-Trace", "b")
		w.WriteHeader(201)
		io.WriteString(w, `{"id": 12345678901234567, "ok": true}`)
	}))
	defer server.Close()
	client := testClient(server)
	auth := Auth{Scheme: AuthBasic, Username: "bot", Secret: "pw"}
	response, err := client.Do(context.Background(), auth, "https://example.com/api", Request{
		Method: "POST", URL: "items", Query: map[string]any{"tag": []any{"a", "b"}, "n": json.Number("2")},
		Headers: map[string]any{"X-Request": "r1"}, Body: map[string]any{"key": "BF-1"}, HasBody: true, IdempotencyKey: "bf:e:n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen.URL.Path != "/api/items" || seen.URL.RawQuery != "n=2&tag=a&tag=b" || seen.Header.Get("X-Request") != "r1" ||
		seen.Header.Get("Content-Type") != "application/json" || seen.Header.Get(IdempotencyHeader) != "bf:e:n" {
		t.Fatalf("request %s %v", seen.URL, seen.Header)
	}
	if user, pass, ok := seen.BasicAuth(); !ok || user != "bot" || pass != "pw" {
		t.Fatal("basic auth not sent")
	}
	if sent != `{"key":"BF-1"}` {
		t.Fatalf("body %q", sent)
	}
	if response.Status != 201 || !response.OK || response.Truncated || response.Headers["x-trace"] != "a, b" {
		t.Fatalf("response %+v", response)
	}
	if _, ok := response.Headers["set-cookie"]; ok {
		t.Fatal("cookies must not reach the node output")
	}
	body := response.Body.(map[string]any)
	if body["id"].(json.Number).String() != "12345678901234567" {
		t.Fatalf("large numbers lose precision: %v", body["id"])
	}
}

func TestDoLimitsAndRedirects(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `["`+strings.Repeat("x", 4000)+`"]`)
		case "/redirect":
			http.Redirect(w, r, "https://127.0.0.1/internal", http.StatusFound)
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "plain")
		}
	}))
	defer server.Close()
	client := testClient(server)
	response, err := client.Do(context.Background(), nil, "", Request{URL: "https://example.com/big", MaxResponse: MinMaxResponse})
	if err != nil || !response.Truncated || len(response.Body.(string)) != MinMaxResponse {
		t.Fatalf("truncation %+v %v", response, err)
	}
	response, err = client.Do(context.Background(), nil, "", Request{URL: "https://example.com/redirect"})
	if err != nil || response.Status != 302 || response.Headers["location"] != "https://127.0.0.1/internal" {
		t.Fatalf("redirects must not be followed: %+v %v", response, err)
	}
	response, err = client.Do(context.Background(), Auth{Scheme: AuthHeader, Header: "X-API-Key", Secret: "k"}, "https://example.com", Request{URL: "text"})
	if err != nil || response.Body != "plain" {
		t.Fatalf("text %+v %v", response, err)
	}
}

func TestSharedTransportRefusesPrivateAddresses(t *testing.T) {
	client := New(jira.NewNetworkClient(jira.NetworkOptions{}).HTTP())
	for _, target := range []string{"https://127.0.0.1/", "https://10.0.0.1/", "https://[::1]/", "https://169.254.169.254/latest/meta-data"} {
		_, err := client.Do(context.Background(), nil, "", Request{URL: target})
		var send *SendError
		if !errors.As(err, &send) || send.Sent {
			t.Errorf("%s: got %v, want an unsent request", target, err)
		}
	}
}

func TestRetryable(t *testing.T) {
	if !Retryable("GET", false) || !Retryable("put", false) || Retryable("POST", false) || Retryable("PATCH", false) || !Retryable("POST", true) {
		t.Fatal("retryable methods")
	}
}
