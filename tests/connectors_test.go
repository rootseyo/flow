package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

const (
	cloudClientID     = "fixture-jira-cloud-app"
	cloudClientSecret = "fixture-jira-cloud-secret"
	secondJiraCloudID = "95f5323d-c605-4a27-ab66-91bab7782562"
	dcHost            = "jira.example.test"
	dcClientID        = "0123456789abcdef0123456789abcdef"
	dcClientSecret    = "dc-secret-value-123456"
	googleClientID    = "test-client.apps.googleusercontent.com"
	googleSecret      = "google-secret-value"
	confluenceID      = "8f2b2a5e-6a3e-4c55-9d62-5c0a2a0d1e77"
	hookHost          = "api.hooks.example.test"
	hookToken         = "hook-token-value/123"
)

// hook plays a customer's HTTPS API reached through an http connection.
func (m *mockServices) hook(w http.ResponseWriter, r *http.Request, body []byte) {
	if r.URL.Path == "/public/ping" {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "pong")
		return
	}
	if !m.bearer(r, hookToken) {
		m.json(w, 401, nil)
		return
	}
	m.hooks = append(m.hooks, hookRequest{r.Method, r.URL.Path, r.URL.RawQuery, string(body), r.Header.Get("Idempotency-Key"), r.Header.Get("X-Trace")})
	switch {
	case r.URL.Path == "/v1":
		m.json(w, 200, map[string]any{"service": "hooks"})
	case r.URL.Path == "/v1/items" && r.Method == "POST":
		if m.hookFails > 0 {
			m.hookFails--
			m.json(w, 503, nil)
			return
		}
		var received any
		_ = json.Unmarshal(body, &received)
		m.json(w, 201, map[string]any{"id": fmt.Sprintf("h%d", len(m.hooks)), "received": received})
	case strings.HasPrefix(r.URL.Path, "/v1/items/") && r.Method == "GET":
		m.json(w, 200, map[string]any{"id": strings.TrimPrefix(r.URL.Path, "/v1/items/"), "state": "open"})
	default:
		m.json(w, 404, map[string]string{"error": "not found"})
	}
}

// mockServices plays Jira Data Center, Confluence Cloud (with the Atlassian
// token endpoint) and Google (token endpoint and Gmail).
type mockServices struct {
	t  *testing.T
	mu sync.Mutex
	// OAuth state per provider.
	challenges   map[string]string // provider -> code_challenge from the authorize URL
	dcRefresh    string
	dcAccess     string
	dcRotations  int
	googleScope  string
	googleAccess string
	// Recorded effects.
	dcComments  []any
	pages       []map[string]any
	pageFails   int
	comments    []map[string]any
	mails       []string
	searchStart []int
	// Generic HTTPS service for http.request.
	hooks     []hookRequest
	hookFails int
}

type hookRequest struct {
	Method, Path, Query, Body, Key, Trace string
}

func (m *mockServices) json(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (m *mockServices) bearer(r *http.Request, want string) bool {
	return r.Header.Get("Authorization") == "Bearer "+want
}

func (m *mockServices) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	host := r.Header.Get("X-Test-Host")
	body, _ := io.ReadAll(r.Body)
	switch {
	case host == dcHost:
		m.dataCenter(w, r, body)
	case host == "auth.atlassian.com" && r.URL.Path == "/oauth/token":
		if r.Header.Get("Content-Type") == "application/json" {
			var grant map[string]string
			_ = json.Unmarshal(body, &grant)
			validGrant := grant["grant_type"] == "authorization_code" && (grant["code"] == "jira-cloud-code" || grant["code"] == "jira-cloud-multi") &&
				grant["redirect_uri"] == "http://localhost:8080/api/connections/oauth/callback"
			validRefresh := grant["grant_type"] == "refresh_token" && grant["refresh_token"] == "jira-cloud-refresh"
			if grant["client_id"] != cloudClientID || grant["client_secret"] != cloudClientSecret || (!validGrant && !validRefresh) {
				m.json(w, 401, nil)
				return
			}
			access := "jira-cloud-access"
			if grant["code"] == "jira-cloud-multi" {
				access = "jira-cloud-multi-access"
			}
			m.json(w, 200, map[string]any{"access_token": access, "refresh_token": "jira-cloud-refresh", "token_type": "Bearer", "expires_in": 3600})
			return
		}
		form, _ := url.ParseQuery(string(body))
		if form.Get("client_id") != "conf-client-id" || form.Get("client_secret") != "conf-secret-123456" {
			m.json(w, 401, map[string]string{"error": "invalid_client"})
			return
		}
		m.json(w, 200, map[string]any{"access_token": "conf-access", "token_type": "Bearer", "expires_in": 3600})
	case host == "api.atlassian.com" && r.URL.Path == "/oauth/token/accessible-resources":
		multi := m.bearer(r, "jira-cloud-multi-access")
		if !multi && !m.bearer(r, "jira-cloud-access") {
			m.json(w, 401, nil)
			return
		}
		sites := []map[string]any{
			{"id": confluenceID, "url": "https://confluence.atlassian.net", "scopes": []string{"read:confluence-content.all"}},
			{"id": mockCloud, "name": "Acme Jira", "url": "https://acme.atlassian.net", "scopes": []string{"read:jira-work"}},
		}
		if multi {
			sites = append(sites, map[string]any{"id": secondJiraCloudID, "name": "Engineering Jira", "url": "https://engineering.atlassian.net", "scopes": []string{"read:jira-work"}})
		}
		m.json(w, 200, sites)
	case host == "api.atlassian.com" && (r.URL.Path == "/ex/jira/"+mockCloud+"/rest/api/3/myself" || r.URL.Path == "/ex/jira/"+secondJiraCloudID+"/rest/api/3/myself"):
		if !m.bearer(r, "jira-cloud-access") && !m.bearer(r, "jira-cloud-multi-access") {
			m.json(w, 401, nil)
			return
		}
		m.json(w, 200, map[string]string{"accountId": "cloud-user", "displayName": "Cloud User", "timeZone": "UTC"})
	case host == "api.atlassian.com":
		m.confluence(w, r, body)
	case host == hookHost:
		m.hook(w, r, body)
	case host == "oauth2.googleapis.com":
		m.google(w, r, body)
	case host == "gmail.googleapis.com":
		if !m.bearer(r, m.googleAccess) || r.URL.Path != "/gmail/v1/users/me/messages/send" {
			m.json(w, 401, nil)
			return
		}
		var msg struct{ Raw string }
		_ = json.Unmarshal(body, &msg)
		raw, err := base64.RawURLEncoding.DecodeString(msg.Raw)
		if err != nil {
			m.json(w, 400, nil)
			return
		}
		m.mails = append(m.mails, string(raw))
		m.json(w, 200, map[string]string{"id": fmt.Sprintf("m%d", len(m.mails))})
	default:
		m.t.Errorf("unexpected request %s %s %s", r.Method, host, r.URL)
		w.WriteHeader(404)
	}
}

func verifier(t *testing.T, form url.Values, challenge string) bool {
	t.Helper()
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	return challenge != "" && base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

func (m *mockServices) dataCenter(w http.ResponseWriter, r *http.Request, body []byte) {
	switch {
	case r.URL.Path == "/jira/rest/oauth2/latest/token":
		form, _ := url.ParseQuery(string(body))
		if r.URL.RawQuery != "" || form.Get("client_id") != dcClientID || form.Get("client_secret") != dcClientSecret {
			m.json(w, 401, map[string]string{"error": "invalid_client"})
			return
		}
		switch form.Get("grant_type") {
		case "authorization_code":
			if form.Get("code") != "dc-code" || !verifier(m.t, form, m.challenges["dc"]) ||
				form.Get("redirect_uri") != "http://localhost:8080/api/connections/oauth/callback" {
				m.json(w, 400, map[string]string{"error": "invalid_grant"})
				return
			}
		case "refresh_token":
			if form.Get("refresh_token") != m.dcRefresh {
				m.json(w, 400, map[string]string{"error": "invalid_grant"})
				return
			}
		default:
			m.json(w, 400, nil)
			return
		}
		// Data Center rotates the refresh token on every grant.
		m.dcRotations++
		m.dcAccess, m.dcRefresh = fmt.Sprintf("dc-access-%d", m.dcRotations), fmt.Sprintf("dc-refresh-%d", m.dcRotations)
		m.json(w, 200, map[string]any{"access_token": m.dcAccess, "refresh_token": m.dcRefresh, "token_type": "Bearer", "expires_in": 7200})
	case !m.bearer(r, m.dcAccess):
		m.json(w, 401, nil)
	case r.URL.Path == "/jira/rest/api/2/myself":
		m.json(w, 200, map[string]string{"key": "JIRAUSER10100", "name": "bot", "displayName": "Automation Bot", "timeZone": "Asia/Seoul"})
	case r.URL.Path == "/jira/rest/api/2/search":
		var req struct {
			StartAt    int `json:"startAt"`
			MaxResults int `json:"maxResults"`
		}
		_ = json.Unmarshal(body, &req)
		m.searchStart = append(m.searchStart, req.StartAt)
		issues := []map[string]any{}
		for i := req.StartAt; i < min(req.StartAt+req.MaxResults, 3); i++ {
			issues = append(issues, map[string]any{"id": fmt.Sprint(10000 + i), "key": fmt.Sprintf("DEV-%d", i+1), "fields": map[string]any{
				"summary": fmt.Sprintf("Issue %d", i+1), "status": map[string]string{"name": "Open"}, "updated": "2026-11-26T10:00:00.000+0900",
			}})
		}
		m.json(w, 200, map[string]any{"startAt": req.StartAt, "maxResults": req.MaxResults, "total": 3, "issues": issues})
	case r.URL.Path == "/jira/rest/api/2/issue/DEV-1/comment" && r.Method == http.MethodPost:
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		m.dcComments = append(m.dcComments, req["body"])
		m.json(w, 201, map[string]string{"id": "100"})
	case r.URL.Path == "/jira/rest/api/2/issue/DEV-1":
		m.json(w, 200, map[string]any{"id": "10000", "key": "DEV-1", "fields": map[string]any{
			"updated": "2026-11-26T10:00:00.000+0900", "status": map[string]string{"id": "1", "name": "Open"}}})
	default:
		m.t.Errorf("unexpected Data Center request %s %s", r.Method, r.URL)
		w.WriteHeader(404)
	}
}

func (m *mockServices) confluence(w http.ResponseWriter, r *http.Request, body []byte) {
	prefix := "/ex/confluence/" + confluenceID + "/wiki"
	if !m.bearer(r, "conf-access") || !strings.HasPrefix(r.URL.Path, prefix) {
		m.json(w, 401, nil)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, prefix)
	switch {
	case path == "/rest/api/user/current":
		m.json(w, 200, map[string]string{"accountId": "svc-1", "displayName": "Service Bot"})
	case path == "/api/v2/spaces" && r.URL.Query().Get("keys") == "TEAM":
		m.json(w, 200, map[string]any{"results": []map[string]string{{"id": "123", "key": "TEAM"}}})
	case path == "/api/v2/spaces":
		m.json(w, 200, map[string]any{"results": []any{}})
	case path == "/api/v2/pages" && r.Method == http.MethodPost:
		var page map[string]any
		_ = json.Unmarshal(body, &page)
		page["id"] = fmt.Sprint(9000 + len(m.pages))
		m.pages = append(m.pages, page)
		if m.pageFails > 0 {
			// The page was created but the response was lost.
			m.pageFails--
			w.WriteHeader(502)
			return
		}
		m.json(w, 200, map[string]any{"id": page["id"], "title": page["title"], "_links": map[string]string{"base": "https://example.atlassian.net/wiki", "webui": "/spaces/TEAM/pages/" + page["id"].(string)}})
	case path == "/api/v2/pages":
		results := []map[string]any{}
		for _, p := range m.pages {
			if p["title"] == r.URL.Query().Get("title") && r.URL.Query().Get("space-id") == "123" {
				results = append(results, map[string]any{"id": p["id"], "title": p["title"]})
			}
		}
		m.json(w, 200, map[string]any{"results": results})
	case path == "/api/v2/footer-comments" && r.Method == http.MethodPost:
		var comment map[string]any
		_ = json.Unmarshal(body, &comment)
		m.comments = append(m.comments, comment)
		m.json(w, 200, map[string]string{"id": "c1"})
	default:
		m.t.Errorf("unexpected Confluence request %s %s", r.Method, r.URL)
		w.WriteHeader(404)
	}
}

func (m *mockServices) google(w http.ResponseWriter, r *http.Request, body []byte) {
	form, _ := url.ParseQuery(string(body))
	if r.URL.Path != "/token" || form.Get("client_id") != googleClientID || form.Get("client_secret") != googleSecret {
		m.json(w, 401, map[string]string{"error": "invalid_client"})
		return
	}
	switch form.Get("grant_type") {
	case "authorization_code":
		if form.Get("code") != "google-code" || !verifier(m.t, form, m.challenges["google"]) {
			m.json(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
	case "refresh_token":
		if form.Get("refresh_token") != "google-refresh" {
			m.json(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
	}
	claims, _ := json.Marshal(map[string]any{"iss": "https://accounts.google.com", "aud": googleClientID, "email": "sender@example.test", "email_verified": true})
	m.googleAccess = "google-access-" + rand.Text()[:6]
	m.json(w, 200, map[string]any{
		"access_token": m.googleAccess, "refresh_token": "google-refresh", "token_type": "Bearer", "expires_in": 3600, "scope": m.googleScope,
		"id_token": "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".sig",
	})
}

func TestConnectors(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	mock := &mockServices{t: t, challenges: map[string]string{}, googleScope: "openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/gmail.send"}
	upstream := httptest.NewTLSServer(mock)
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	client := jira.NewClient(transportFunc(func(req *http.Request) (*http.Response, error) {
		copy := req.Clone(req.Context())
		copy.Header.Set("X-Test-Host", req.URL.Hostname())
		copy.URL.Host = target.Host
		return upstream.Client().Transport.RoundTrip(copy)
	}))
	var rawKey [32]byte
	rand.Read(rawKey[:])
	key, _ := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	connections := connection.New(p, key, client)
	connections.Atlassian = &connection.AtlassianApp{ClientID: cloudClientID, ClientSecret: cloudClientSecret}
	connections.Google = &connection.GoogleApp{ClientID: googleClientID, ClientSecret: googleSecret}
	integrations.Configure(p, connections)
	defer integrations.Configure(nil, nil)
	engine := polling.New(p, connections, polling.DefaultOptions())
	inserter, _ := queue.Inserter(p)
	store := auth.NewStore(p)
	password := rand.Text()
	if err := store.CreateAccount(ctx, "connectors@example.test", password, "Connectors", "UTC"); err != nil {
		t.Fatal(err)
	}
	session, _ := store.Login(ctx, "connectors@example.test", password)
	srv := httptest.NewServer(server.New(store, web.Assets(), false, connections, workflow.New(p, inserter), polling.NewManager(p, engine, inserter)))
	defer srv.Close()
	worker, err := queue.New(p, queue.Config{Workers: 2, Workflows: true, RetryPolicy: fastRetry{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { stopWorker(t, worker) }()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	send := func(method, path string, body any, cookies ...*http.Cookie) *http.Response {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			reader = bytes.NewReader(data)
		}
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, reader)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: session})
		for _, c := range cookies {
			req.AddCookie(c)
		}
		res, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	call := func(method, path string, body any, want int, out any) {
		t.Helper()
		res := send(method, path, body)
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	callBody := func(method, path string, body any, want int) string {
		t.Helper()
		res := send(method, path, body)
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		return string(data)
	}
	type conn struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Email    string `json:"email"`
		Support  string `json:"support"`
		Revision int64  `json:"revision"`
	}
	// consent runs the browser part of the authorization code flow.
	consent := func(id, provider, code string, tamper bool) (string, *http.Response) {
		t.Helper()
		res := send("POST", "/api/v1/connections/"+id+"/authorize", nil)
		defer res.Body.Close()
		var started struct{ URL string }
		json.NewDecoder(res.Body).Decode(&started)
		if res.StatusCode != 200 || started.URL == "" {
			t.Fatalf("authorize: %d", res.StatusCode)
		}
		var binding *http.Cookie
		for _, c := range res.Cookies() {
			if c.Name == "brightflow_connect" {
				binding = c
			}
		}
		u, _ := url.Parse(started.URL)
		q := u.Query()
		if provider != "jira-cloud" && q.Get("code_challenge_method") != "S256" {
			t.Fatal("authorization URL is missing PKCE")
		}
		if provider == "jira-cloud" && (u.Host != "auth.atlassian.com" || u.Path != "/authorize" ||
			q.Get("audience") != "api.atlassian.com" || q.Get("prompt") != "consent" ||
			q.Get("client_id") != cloudClientID || !strings.Contains(q.Get("scope"), "offline_access")) {
			t.Fatal("unexpected Jira Cloud consent request")
		}
		if q.Get("redirect_uri") != "http://localhost:8080/api/connections/oauth/callback" || binding == nil {
			t.Fatalf("authorization URL lacks PKCE or redirect: %s", started.URL)
		}
		mock.mu.Lock()
		mock.challenges[provider] = q.Get("code_challenge")
		mock.mu.Unlock()
		if tamper {
			binding = &http.Cookie{Name: "brightflow_connect", Value: "someone-else"}
		}
		back := send("GET", "/api/connections/oauth/callback?state="+url.QueryEscape(q.Get("state"))+"&code="+code, nil, binding)
		back.Body.Close()
		if back.StatusCode != http.StatusSeeOther {
			t.Fatalf("callback: %d", back.StatusCode)
		}
		return started.URL, back
	}
	authorize := func(id, provider, code string, tamper bool) string {
		started, back := consent(id, provider, code, tamper)
		return started + " -> " + back.Header.Get("Location")
	}
	runManual := func(name string, definition string, input map[string]any) map[string]any {
		t.Helper()
		var created struct{ ID string }
		call("POST", "/api/v1/workflows", map[string]any{"name": name, "definition": json.RawMessage(definition)}, 201, &created)
		if input == nil {
			input = map[string]any{}
		}
		var execution struct{ ID string }
		call("POST", "/api/v1/workflows/"+created.ID+"/versions/1/executions", map[string]any{"input": input}, 202, &execution)
		var result map[string]any
		for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			call("GET", "/api/v1/executions/"+execution.ID, nil, 200, &result)
			if s := result["status"]; s != "queued" && s != "running" {
				return result
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s did not finish", name)
			}
		}
	}
	nodeOutput := func(result map[string]any, id string) map[string]any {
		t.Helper()
		nodes, _ := result["nodes"].([]any)
		for _, n := range nodes {
			node := n.(map[string]any)
			if node["nodeId"] == id {
				out, _ := node["output"].(map[string]any)
				return out
			}
		}
		t.Fatalf("no node %s in %v", id, result)
		return nil
	}

	// The connector catalogue reports Gmail as available because Google is configured.
	type catalogueItems struct {
		Items []struct {
			Type        string
			Available   bool
			AuthMethods []struct{ Type string }
		}
	}
	dataCenterOffered := func(c catalogueItems) bool {
		for _, method := range c.Items[0].AuthMethods {
			if method.Type == "oauth_authorization_code" {
				return true
			}
		}
		return false
	}
	var catalogue catalogueItems
	call("GET", "/api/v1/connectors", nil, 200, &catalogue)
	if len(catalogue.Items) != 4 || !catalogue.Items[2].Available || catalogue.Items[2].Type != "gmail" || catalogue.Items[3].Type != "http" {
		t.Fatalf("connectors: %+v", catalogue)
	}

	t.Run("jira cloud app", func(t *testing.T) {
		var cloud, other conn
		body := map[string]any{"name": "Jira Cloud", "connector": "jira", "authType": "oauth_authorization_code", "site": "https://acme.atlassian.net"}
		call("POST", "/api/v1/connections", body, 201, &cloud)
		if cloud.Status != "CONFIGURATION_REQUIRED" {
			t.Fatalf("new Jira Cloud status: %s", cloud.Status)
		}
		body["name"] = "Different Jira Cloud site"
		body["site"] = "https://different.atlassian.net"
		call("POST", "/api/v1/connections", body, 201, &other)
		if got := authorize(other.ID, "jira-cloud", "jira-cloud-code", false); !strings.HasSuffix(got, "connection_error=jira_cloud_site_not_granted") {
			t.Fatal("callback accepted a site missing from the grant")
		}
		if got := authorize(cloud.ID, "jira-cloud", "jira-cloud-code", true); !strings.HasSuffix(got, "connection_error=authorization_failed") {
			t.Fatal("callback accepted a different browser")
		}
		if got := authorize(cloud.ID, "jira-cloud", "jira-cloud-code", false); !strings.HasSuffix(got, "/?connection="+cloud.ID) {
			t.Fatal("callback did not complete the Jira Cloud connection")
		}
		call("GET", "/api/v1/connections/"+cloud.ID, nil, 200, &cloud)
		if cloud.Status != "CONNECTED" {
			t.Fatalf("authorized Jira Cloud status: %s", cloud.Status)
		}
		// Force the stored token to expire and test with a new process.
		if _, err := p.Exec(ctx, "UPDATE oauth_tokens SET expires_at = now() - interval '1 minute', obtained_at = now() - interval '3 hours' WHERE connection_id = $1", cloud.ID); err != nil {
			t.Fatal(err)
		}
		fresh := connection.New(p, key, client)
		fresh.Atlassian = connections.Atlassian
		actor, err := store.Me(ctx, session)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fresh.Test(ctx, connection.Ref{ID: cloud.ID, Workspace: actor.WorkspaceID}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("jira cloud consent before creating a connection", func(t *testing.T) {
		if got := authorize("jira-cloud", "jira-cloud", "jira-cloud-code", true); !strings.HasSuffix(got, "connection_error=authorization_failed") {
			t.Fatal("accepted OAuth state with a different browser binding")
		}
		_, back := consent("jira-cloud", "jira-cloud", "jira-cloud-code", false)
		location := back.Header.Get("Location")
		if !strings.HasPrefix(location, "/?connection=") {
			t.Fatalf("expected a single site connection, got %s", location)
		}
		var saved connection.Connection
		call("GET", "/api/v1/connections/"+strings.TrimPrefix(location, "/?connection="), nil, 200, &saved)
		if saved.Name != "Acme Jira" || saved.CloudID != mockCloud || saved.Status != "CONNECTED" {
			t.Fatal("the single site did not become a named connection")
		}

		_, back = consent("jira-cloud", "jira-cloud", "jira-cloud-multi", false)
		if back.Header.Get("Location") != "/connections" {
			t.Fatal("multiple sites should require a choice")
		}
		var binding *http.Cookie
		for _, cookie := range back.Cookies() {
			if cookie.Name == "brightflow_jira_sites" && cookie.HttpOnly {
				binding = cookie
			}
		}
		if binding == nil {
			t.Fatal("site choice is not bound to the browser")
		}
		const sitesPath = "/api/v1/connections/jira-cloud/sites"
		var options struct{ Items []connection.JiraCloudSite }
		call("GET", sitesPath, nil, 200, &options)
		if len(options.Items) != 0 {
			t.Fatal("site choices were exposed without the binding")
		}
		res := send("GET", sitesPath, nil, binding)
		if err := json.NewDecoder(res.Body).Decode(&options); err != nil {
			res.Body.Close()
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 || len(options.Items) != 2 || options.Items[1].ID != secondJiraCloudID {
			t.Fatalf("unexpected site choices: %+v", options.Items)
		}
		res = send("POST", sitesPath, map[string]string{"siteId": confluenceID}, binding)
		res.Body.Close()
		if res.StatusCode != 422 {
			t.Fatal("an ungranted site was accepted")
		}
		pick := map[string]string{"siteId": secondJiraCloudID}
		res = send("POST", sitesPath, pick, binding)
		var created struct{ ID string }
		err := json.NewDecoder(res.Body).Decode(&created)
		res.Body.Close()
		if err != nil || res.StatusCode != 201 || created.ID == "" {
			t.Fatalf("select site: %d, %v", res.StatusCode, err)
		}
		call("GET", "/api/v1/connections/"+created.ID, nil, 200, &saved)
		if saved.Name != "Engineering Jira" || saved.Site != "https://engineering.atlassian.net" || saved.Status != "CONNECTED" {
			t.Fatal("the selected site did not become a named connection")
		}
		res = send("POST", sitesPath, pick, binding)
		res.Body.Close()
		if res.StatusCode != 422 {
			t.Fatal("a saved site choice was replayed")
		}
	})

	t.Run("jira data center", func(t *testing.T) {
		dcInput := map[string]any{"name": "DC", "connector": "jira", "authType": "oauth_authorization_code",
			"site": "https://" + dcHost + "/jira", "clientId": dcClientID, "clientSecret": dcClientSecret}
		// BrightFlow is Atlassian Cloud only: new Data Center connections are refused by default (ADR 0022).
		if dataCenterOffered(catalogue) {
			t.Fatalf("Data Center offered by default: %+v", catalogue)
		}
		if body := callBody("POST", "/api/v1/connections", dcInput, 422); !strings.Contains(body, "data_center_not_available") {
			t.Fatalf("default Data Center create: %s", body)
		}
		connections.AllowDataCenter = true
		var allowed catalogueItems
		call("GET", "/api/v1/connectors", nil, 200, &allowed)
		if !dataCenterOffered(allowed) {
			t.Fatalf("Data Center not offered when allowed: %+v", allowed)
		}
		call("POST", "/api/v1/connections", map[string]any{"name": "Cloud as DC", "connector": "jira", "authType": "oauth_authorization_code",
			"site": "https://acme.atlassian.net", "clientId": dcClientID, "clientSecret": dcClientSecret}, 422, nil)
		var dc conn
		call("POST", "/api/v1/connections", dcInput, 201, &dc)
		if dc.Status != "CONFIGURATION_REQUIRED" || dc.Support != "pending_verification" {
			t.Fatalf("new DC connection: %+v", dc)
		}
		// Once creation is refused again, the existing Data Center connection
		// can still be read, edited and authorized; the flow below runs on it.
		connections.AllowDataCenter = false
		call("GET", "/api/v1/connections/"+dc.ID, nil, 200, nil)
		renamed := maps.Clone(dcInput)
		renamed["name"], renamed["clientSecret"], renamed["revision"] = "DC renamed", "", dc.Revision
		call("PUT", "/api/v1/connections/"+dc.ID, renamed, 200, &dc)
		// A Jira Cloud connection cannot be turned into a Data Center one.
		var cloud conn
		call("POST", "/api/v1/connections", map[string]any{"name": "Cloud", "connector": "jira", "authType": "oauth_client_credentials",
			"cloudId": "8f3c1e2a-5b6d-4c7e-9f80-1a2b3c4d5e6f", "clientId": "cloud-client-id", "clientSecret": "cloud-secret-123456"}, 201, &cloud)
		converted := maps.Clone(dcInput)
		converted["revision"] = cloud.Revision
		if body := callBody("PUT", "/api/v1/connections/"+cloud.ID, converted, 422); !strings.Contains(body, "data_center_not_available") {
			t.Fatalf("Cloud to Data Center: %s", body)
		}
		call("DELETE", "/api/v1/connections/"+cloud.ID+"?revision="+strconv.FormatInt(cloud.Revision, 10), nil, 204, nil)
		// Before authorization the connection cannot be used.
		call("POST", "/api/v1/connections/"+dc.ID+"/test", nil, 422, nil)
		// A callback from another browser (wrong binding cookie) is refused.
		if got := authorize(dc.ID, "dc", "dc-code", true); !strings.HasSuffix(got, "connection_error=authorization_failed") {
			t.Fatalf("tampered callback: %s", got)
		}
		got := authorize(dc.ID, "dc", "dc-code", false)
		if !strings.Contains(got, "https://"+dcHost+"/jira/rest/oauth2/latest/authorize?") || !strings.Contains(got, "scope=WRITE") || !strings.HasSuffix(got, "/?connection="+dc.ID) {
			t.Fatalf("authorization: %s", got)
		}
		call("GET", "/api/v1/connections/"+dc.ID, nil, 200, &dc)
		if dc.Status != "CONNECTED" {
			t.Fatalf("after authorization: %+v", dc)
		}
		var me struct{ AccountID, DisplayName string }
		call("POST", "/api/v1/connections/"+dc.ID+"/test", nil, 200, &me)
		if me.AccountID != "JIRAUSER10100" {
			t.Fatalf("myself: %+v", me)
		}
		// The stored refresh token is encrypted, never plain text.
		var stored []byte
		p.QueryRow(ctx, `SELECT ciphertext FROM credentials WHERE connection_id = $1`, dc.ID).Scan(&stored)
		if bytes.Contains(stored, []byte("dc-refresh")) || bytes.Contains(stored, []byte(dcClientSecret)) {
			t.Fatal("credential stored in plain text")
		}
		// An expired access token is refreshed; Data Center rotates the refresh token.
		p.Exec(ctx, `UPDATE oauth_tokens SET expires_at = now() - interval '1 minute', obtained_at = now() - interval '3 hours' WHERE connection_id = $1`, dc.ID)
		connections = connection.New(p, key, client) // a new process: no in-memory token
		connections.Google = &connection.GoogleApp{ClientID: googleClientID, ClientSecret: googleSecret}
		integrations.Configure(p, connections)
		before := mock.dcRotations
		result := runManual("DC flow", `{"schemaVersion":1,"nodes":[
			{"id":"start","type":"core.trigger","config":{}},
			{"id":"search","type":"jira.searchIssues","config":{"connectionId":"`+dc.ID+`","query":"'project = DEV'","maxResults":2}},
			{"id":"comment","type":"jira.addComment","config":{"connectionId":"`+dc.ID+`","issue":"input.issue","text":"'Seen ' + string(nodes.search.count)"}}],
			"edges":[{"from":"start","to":"search"},{"from":"search","to":"comment"}]}`, map[string]any{"issue": "DEV-1"})
		if result["status"] != "succeeded" {
			t.Fatalf("DC workflow: %v", result)
		}
		search := nodeOutput(result, "search")
		if search["count"] != float64(2) || search["more"] != true || !strings.Contains(search["text"].(string), "DEV-1 [Open] Issue 1") {
			t.Fatalf("search output: %v", search)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if mock.dcRotations != before+1 {
			t.Fatalf("expected one refresh, got %d", mock.dcRotations-before)
		}
		if len(mock.dcComments) != 1 || mock.dcComments[0] != "Seen 2" {
			t.Fatalf("Data Center comment must be plain text: %#v", mock.dcComments)
		}
		var rotated []byte
		p.QueryRow(ctx, `SELECT ciphertext FROM credentials WHERE connection_id = $1`, dc.ID).Scan(&rotated)
		if bytes.Equal(rotated, stored) {
			t.Fatal("rotated refresh token was not stored")
		}
	})

	t.Run("confluence", func(t *testing.T) {
		call("POST", "/api/v1/connections", map[string]any{"name": "Wiki", "connector": "confluence", "authType": "api_token",
			"cloudId": confluenceID, "token": "abcdefghijkl"}, 422, nil)
		var wiki conn
		call("POST", "/api/v1/connections", map[string]any{"name": "Wiki", "connector": "confluence", "authType": "oauth_client_credentials",
			"cloudId": confluenceID, "clientId": "conf-client-id", "clientSecret": "conf-secret-123456"}, 201, &wiki)
		var me struct{ AccountID string }
		call("POST", "/api/v1/connections/"+wiki.ID+"/test", nil, 200, &me)
		if me.AccountID != "svc-1" {
			t.Fatalf("confluence test: %+v", me)
		}
		// Jira-only operations are refused for a Confluence connection.
		call("POST", "/api/v1/connections/"+wiki.ID+"/refresh", nil, 422, nil)
		// A Jira node cannot use a Confluence connection.
		wrong := runManual("Wrong type", `{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},
			{"id":"c","type":"jira.addComment","config":{"connectionId":"`+wiki.ID+`","issue":"'DEV-1'","text":"'x'"}}],"edges":[{"from":"start","to":"c"}]}`, nil)
		if wrong["status"] != "failed" || wrong["errorCode"] != "wrong_connection_type" {
			t.Fatalf("wrong connection type: %v", wrong)
		}
		// The first create loses its response; reconciliation finds the page instead of creating it twice.
		mock.mu.Lock()
		mock.pageFails = 1
		mock.mu.Unlock()
		result := runManual("Wiki flow", `{"schemaVersion":1,"nodes":[
			{"id":"start","type":"core.trigger","config":{}},
			{"id":"page","type":"confluence.createPage","config":{"connectionId":"`+wiki.ID+`","space":"'TEAM'","title":"input.title","body":"'<b>bold</b>\\nline 2'"}},
			{"id":"note","type":"confluence.addComment","config":{"connectionId":"`+wiki.ID+`","page":"nodes.page.pageId","text":"'Created by BrightFlow'"}}],
			"edges":[{"from":"start","to":"page"},{"from":"page","to":"note"}]}`, map[string]any{"title": "Release notes"})
		if result["status"] != "succeeded" {
			t.Fatalf("confluence workflow: %v", result)
		}
		page := nodeOutput(result, "page")
		if page["reconciled"] != true || page["pageId"] != "9000" {
			t.Fatalf("page output: %v", page)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.pages) != 1 {
			t.Fatalf("expected one page, got %d", len(mock.pages))
		}
		storage := mock.pages[0]["body"].(map[string]any)["value"]
		if storage != "<p>&lt;b&gt;bold&lt;/b&gt;</p><p>line 2</p>" {
			t.Fatalf("page body not escaped storage format: %v", storage)
		}
		if len(mock.comments) != 1 || mock.comments[0]["pageId"] != "9000" {
			t.Fatalf("comments: %v", mock.comments)
		}
	})

	t.Run("gmail", func(t *testing.T) {
		var mail conn
		call("POST", "/api/v1/connections", map[string]any{"name": "Mail", "connector": "gmail", "authType": "oauth_authorization_code", "clientSecret": "nope-nope"}, 422, nil)
		call("POST", "/api/v1/connections", map[string]any{"name": "Mail", "connector": "gmail", "authType": "oauth_authorization_code"}, 201, &mail)
		// Consent without gmail.send is rejected.
		mock.mu.Lock()
		mock.googleScope = "openid https://www.googleapis.com/auth/userinfo.email"
		mock.mu.Unlock()
		if got := authorize(mail.ID, "google", "google-code", false); !strings.HasSuffix(got, "connection_error=gmail_send_not_granted") {
			t.Fatalf("missing scope: %s", got)
		}
		mock.mu.Lock()
		mock.googleScope = "openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/gmail.send"
		mock.mu.Unlock()
		got := authorize(mail.ID, "google", "google-code", false)
		if !strings.HasPrefix(got, "https://accounts.google.com/o/oauth2/v2/auth?") || !strings.Contains(got, "access_type=offline") ||
			!strings.Contains(got, "gmail.send") || strings.Contains(got, "mail.google.com") || !strings.HasSuffix(got, "/?connection="+mail.ID) {
			t.Fatalf("google authorization: %s", got)
		}
		call("GET", "/api/v1/connections/"+mail.ID, nil, 200, &mail)
		if mail.Status != "CONNECTED" || mail.Email != "sender@example.test" {
			t.Fatalf("gmail connection: %+v", mail)
		}
		call("POST", "/api/v1/connections/"+mail.ID+"/test", nil, 200, nil)
		result := runManual("Mail flow", `{"schemaVersion":1,"nodes":[
			{"id":"start","type":"core.trigger","config":{}},
			{"id":"mail","type":"gmail.sendEmail","config":{"connectionId":"`+mail.ID+`","to":"input.to","subject":"'주간 보고 ' + input.week","body":"'안녕하세요\\n본문'"}}],
			"edges":[{"from":"start","to":"mail"}]}`, map[string]any{"to": []string{"a@example.test", "b@example.test"}, "week": "48"})
		if result["status"] != "succeeded" || nodeOutput(result, "mail")["from"] != "sender@example.test" {
			t.Fatalf("gmail workflow: %v", result)
		}
		bad := runManual("Header injection", `{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},
			{"id":"mail","type":"gmail.sendEmail","config":{"connectionId":"`+mail.ID+`","to":"'a@example.test\\r\\nBcc: x@example.test'","subject":"'s'","body":"'b'"}}],"edges":[{"from":"start","to":"mail"}]}`, nil)
		if bad["status"] != "failed" || bad["errorCode"] != "invalid_recipients" {
			t.Fatalf("header injection: %v", bad)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.mails) != 1 {
			t.Fatalf("expected one mail, got %d", len(mock.mails))
		}
		raw := mock.mails[0]
		if !strings.Contains(raw, "To: a@example.test, b@example.test\r\n") || !strings.Contains(raw, "Subject: =?UTF-8?b?") || strings.Contains(raw, "Bcc") {
			t.Fatalf("raw message: %s", raw)
		}
	})

	t.Run("http request", func(t *testing.T) {
		// Base URLs must be public HTTPS on port 443 and not Atlassian hosts.
		for _, site := range []string{"http://" + hookHost, "https://" + hookHost + ":8443", "https://acme.atlassian.net"} {
			call("POST", "/api/v1/connections", map[string]any{"name": "Bad", "connector": "http", "authType": "http_bearer", "site": site, "token": hookToken}, 422, nil)
		}
		call("POST", "/api/v1/connections", map[string]any{"name": "Bad", "connector": "http", "authType": "http_header", "site": "https://" + hookHost, "clientId": "Host", "token": hookToken}, 422, nil)
		var hooks conn
		call("POST", "/api/v1/connections", map[string]any{"name": "Hooks", "connector": "http", "authType": "http_bearer", "site": "https://" + hookHost + "/v1/", "token": hookToken}, 201, &hooks)
		if hooks.Support != "supported" {
			t.Fatalf("http connection: %+v", hooks)
		}
		var stored []byte
		p.QueryRow(ctx, `SELECT ciphertext FROM credentials WHERE connection_id = $1`, hooks.ID).Scan(&stored)
		if bytes.Contains(stored, []byte(hookToken)) {
			t.Fatal("credential stored in plain text")
		}
		res := send("GET", "/api/v1/connections/"+hooks.ID, nil)
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if bytes.Contains(data, []byte(hookToken)) || !bytes.Contains(data, []byte(`"site":"https://`+hookHost+`/v1"`)) {
			t.Fatalf("connection response: %s", data)
		}
		call("POST", "/api/v1/connections/"+hooks.ID+"/test", nil, 200, nil)

		// A POST with values from the input, then a GET that uses the POST's response.
		result := runManual("HTTP flow", `{"schemaVersion":1,"nodes":[
			{"id":"start","type":"core.trigger","config":{}},
			{"id":"post","type":"http.request","config":{"connectionId":"`+hooks.ID+`","method":"POST","url":"'items'",
				"headers":"{'X-Trace': input.key}","body":"{'key': input.key, 'count': 2}"}},
			{"id":"get","type":"http.request","config":{"connectionId":"`+hooks.ID+`","method":"GET","url":"'/items/' + nodes.post.body.id",
				"query":"{'expand': ['a', 'b']}"}},
			{"id":"open","type":"http.request","config":{"method":"GET","url":"'https://`+hookHost+`/public/ping'"}}],
			"edges":[{"from":"start","to":"post"},{"from":"post","to":"get"},{"from":"get","to":"open"}]}`, map[string]any{"key": "BF-7"})
		if result["status"] != "succeeded" {
			t.Fatalf("http workflow: %v", result)
		}
		post, get, open := nodeOutput(result, "post"), nodeOutput(result, "get"), nodeOutput(result, "open")
		if post["status"] != float64(201) || post["ok"] != true || post["body"].(map[string]any)["received"].(map[string]any)["key"] != "BF-7" {
			t.Fatalf("post output: %v", post)
		}
		if get["body"].(map[string]any)["state"] != "open" || open["body"] != "pong" || post["headers"].(map[string]any)["content-type"] != "application/json" {
			t.Fatalf("get output: %v %v", get, open)
		}

		// A failed POST without an idempotency key is not repeated.
		mock.mu.Lock()
		mock.hookFails, mock.hooks = 1, nil
		mock.mu.Unlock()
		once := runManual("POST once", `{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},
			{"id":"post","type":"http.request","config":{"connectionId":"`+hooks.ID+`","method":"POST","url":"'items'","body":"'x'","bodyType":"text"}}],
			"edges":[{"from":"start","to":"post"}]}`, nil)
		if once["status"] != "failed" || once["errorCode"] != "http_server_error" || nodeOutput(once, "post")["status"] != float64(503) {
			t.Fatalf("POST once: %v", once)
		}
		// With an idempotency key it is retried with the same key.
		mock.mu.Lock()
		mock.hookFails = 1
		mock.mu.Unlock()
		retried := runManual("POST retried", `{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},
			{"id":"post","type":"http.request","config":{"connectionId":"`+hooks.ID+`","method":"POST","url":"'items'","body":"{'a': 1}","sendIdempotencyKey":true}}],
			"edges":[{"from":"start","to":"post"}]}`, nil)
		if retried["status"] != "succeeded" {
			t.Fatalf("POST retried: %v", retried)
		}
		// Secrets in node headers, other hosts and private addresses are refused.
		for name, config := range map[string]string{
			"http_secret_header_requires_connection": `{"method":"GET","url":"'https://` + hookHost + `/v1'","headers":"{'Authorization': 'Bearer ' + input.key}"}`,
			"http_url_outside_connection":            `{"connectionId":"` + hooks.ID + `","method":"GET","url":"'https://elsewhere.example.test/v1'"}`,
			"http_host_not_allowed":                  `{"method":"GET","url":"'https://acme.atlassian.net/rest/api/3/myself'"}`,
		} {
			bad := runManual(name, `{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},
				{"id":"req","type":"http.request","config":`+config+`}],"edges":[{"from":"start","to":"req"}]}`, map[string]any{"key": "k"})
			if bad["status"] != "failed" || bad["errorCode"] != name {
				t.Fatalf("%s: %v", name, bad)
			}
		}
		// failOnHttpError=false hands any status to the next node.
		lenient := runManual("Lenient", `{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},
			{"id":"req","type":"http.request","config":{"connectionId":"`+hooks.ID+`","method":"GET","url":"'missing'","failOnHttpError":false}},
			{"id":"check","type":"core.condition","config":{"expression":"nodes.req.status == 404"}}],
			"edges":[{"from":"start","to":"req"},{"from":"req","to":"check"}]}`, nil)
		if lenient["status"] != "succeeded" || nodeOutput(lenient, "req")["status"] != float64(404) {
			t.Fatalf("lenient: %v", lenient)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		var posts []hookRequest
		for _, h := range mock.hooks {
			if h.Method == "POST" {
				posts = append(posts, h)
			}
		}
		if len(posts) != 3 || posts[0].Key != "" || posts[1].Body != `{"a":1}` || posts[1].Key == "" || posts[1].Key != posts[2].Key {
			t.Fatalf("POST requests: %+v", posts)
		}
	})

	t.Run("templates", func(t *testing.T) {
		var templates struct {
			Items []struct {
				ID, Start string
				Apps      []string
			}
		}
		call("GET", "/api/v1/workflow-templates", nil, 200, &templates)
		if len(templates.Items) < 8 {
			t.Fatalf("templates: %+v", templates)
		}
	})
}
