package tests

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/operator"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/sso"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// mockSSO is a Bright SSO provider. Each authorize request is approved for the
// configured profile unless deny is set.
type mockSSO struct {
	mu         sync.Mutex
	srv        *httptest.Server
	profile    map[string]any
	deny       bool
	issuer     string // issuer placed on the callback (defaults to the server URL)
	challenges map[string]string
	tokens     map[string]map[string]any
}

func newMockSSO(t *testing.T) *mockSSO {
	m := &mockSSO{challenges: map[string]string{}, tokens: map[string]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/sso/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != "brightflow" || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" ||
			q.Get("scope") != "profile" || len(q.Get("code_challenge")) != 43 || len(q.Get("state")) < 22 {
			t.Errorf("bad authorize request %s", r.URL.RawQuery)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		target, _ := url.Parse(q.Get("redirect_uri"))
		values := url.Values{"state": {q.Get("state")}, "iss": {m.issuerValue()}}
		if m.deny {
			values.Set("error", "access_denied")
		} else {
			code := strings.Repeat("c", 10) + base64.RawURLEncoding.EncodeToString([]byte(time.Now().String()))
			m.challenges[code] = q.Get("code_challenge")
			values.Set("code", code)
		}
		target.RawQuery = values.Encode()
		http.Redirect(w, r, target.String(), http.StatusSeeOther)
	})
	mux.HandleFunc("POST /api/sso/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		m.mu.Lock()
		defer m.mu.Unlock()
		challenge, ok := m.challenges[r.PostForm.Get("code")]
		delete(m.challenges, r.PostForm.Get("code"))
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge || r.PostForm.Get("client_id") != "brightflow" {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		token := base64.RawURLEncoding.EncodeToString(sum[:])
		m.tokens[token] = m.profile
		json.NewEncoder(w).Encode(map[string]any{"access_token": token, "token_type": "Bearer", "expires_in": 300, "scope": "profile"})
	})
	mux.HandleFunc("GET /api/sso/userinfo", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		profile, ok := m.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok || r.Header.Get("X-SSO-Client-ID") != "brightflow" {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(profile)
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockSSO) issuerValue() string {
	if m.issuer != "" {
		return m.issuer
	}
	return m.srv.URL
}

func (m *mockSSO) set(sub, email, name string, change func(map[string]any)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deny, m.issuer = false, ""
	m.profile = map[string]any{"iss": m.srv.URL, "sub": sub, "aud": "brightflow", "email": email, "email_verified": false, "name": name,
		"consent": map[string]any{"terms_version": "2026-11", "privacy_version": "2026-11", "accepted_at": time.Now().Format(time.RFC3339)}}
	if change != nil {
		change(m.profile)
	}
}

func TestHostedOperation(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	provider := newMockSSO(t)
	inserter, _ := queue.Inserter(p)
	store := auth.NewStore(p)
	rawKey := sha256.Sum256([]byte("hosted-test-key"))
	key, err := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	if err != nil {
		t.Fatal(err)
	}
	connections := connection.New(p, key, jira.NewClient(http.DefaultTransport))
	connections.Hosted = true
	var app *httptest.Server
	app = httptest.NewUnstartedServer(nil)
	app.Start()
	defer app.Close()
	cfg := sso.Config{Issuer: provider.srv.URL, ClientID: "brightflow", RedirectURI: app.URL + "/api/auth/sso/callback",
		TermsVersion: "2026-11", PrivacyVersion: "2026-11", Timezone: "Asia/Seoul"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	app.Config.Handler = server.New(store, web.Assets(), false, connections, workflow.New(p, inserter), polling.NewManager(p, nil, inserter),
		server.WithSSO(sso.New(cfg, p, store, nil)))
	operatorToken := strings.Repeat("t", 40)
	ops := httptest.NewServer(operator.Handler(operator.New(p, system.New(p, false)), operatorToken))
	defer ops.Close()

	// signIn runs the full browser flow and returns the final URL and the session cookie.
	signIn := func(jar http.CookieJar) (*url.URL, string) {
		t.Helper()
		if jar == nil {
			jar, _ = cookiejar.New(nil)
		}
		client := &http.Client{Jar: jar}
		res, err := client.Get(app.URL + "/api/auth/sso/start")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		session := ""
		appURL, _ := url.Parse(app.URL)
		for _, c := range jar.Cookies(appURL) {
			if c.Name == "brightflow_session" {
				session = c.Value
			}
		}
		return res.Request.URL, session
	}
	call := func(base, method, path, cookie, bearer string, body any, want int, out any) string {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			reader = bytes.NewReader(data)
		}
		req, _ := http.NewRequestWithContext(ctx, method, base+path, reader)
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: cookie})
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		if out != nil {
			json.Unmarshal(data, out)
		}
		return string(data)
	}
	ssoError := func(u *url.URL) string { return u.Query().Get("sso_error") }
	scalar := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Hosted instances have no first-run setup.
	if body := call(app.URL, "GET", "/api/v1/setup", "", "", nil, 200, nil); !strings.Contains(body, `"sso":true`) {
		t.Fatalf("setup status %s", body)
	}
	call(app.URL, "POST", "/api/v1/setup", "", "", map[string]any{"email": "x@example.test", "password": strings.Repeat("p", 12), "workspace": "W", "timezone": "UTC"}, 403, nil)

	// First sign-in creates the user and a workspace; the second reuses them.
	provider.set("sub-alice", "Alice@Example.test", "Alice", nil)
	final, alice := signIn(nil)
	if final.Path != "/" || final.RawQuery != "" || alice == "" {
		t.Fatalf("sign-up ended at %s (session %t)", final, alice != "")
	}
	var me auth.Identity
	call(app.URL, "GET", "/api/v1/auth/me", alice, "", nil, 200, &me)
	if me.Email != "alice@example.test" || me.Role != "Administrator" || me.Workspace != "Alice's workspace" || me.Timezone != "Asia/Seoul" {
		t.Fatalf("unexpected identity %+v", me)
	}
	if _, again := signIn(nil); again == "" || scalar(`SELECT count(*) FROM workspaces`) != 1 {
		t.Fatal("a returning subject must reuse its workspace")
	}

	// The same (unverified) email under another subject is a different account.
	provider.set("sub-mallory", "alice@example.test", "Mallory", nil)
	_, mallory := signIn(nil)
	var other auth.Identity
	call(app.URL, "GET", "/api/v1/auth/me", mallory, "", nil, 200, &other)
	if other.WorkspaceID == me.WorkspaceID || scalar(`SELECT count(*) FROM users`) != 2 {
		t.Fatalf("emails must not merge accounts: %+v", other)
	}

	// Refusals.
	provider.set("sub-bob", "bob@example.test", "Bob", nil)
	provider.deny = true
	if u, s := signIn(nil); ssoError(u) != "access_denied" || s != "" {
		t.Fatalf("deny: %s", u)
	}
	provider.set("sub-bob", "bob@example.test", "Bob", func(p map[string]any) {
		p["consent"].(map[string]any)["terms_version"] = "2026-01"
	})
	if u, _ := signIn(nil); ssoError(u) != "consent_outdated" {
		t.Fatalf("old consent: %s", u)
	}
	provider.set("sub-bob", "bob@example.test", "Bob", func(p map[string]any) { p["aud"] = "other-service" })
	if u, _ := signIn(nil); ssoError(u) != "sso_failed" {
		t.Fatalf("audience: %s", u)
	}
	provider.set("sub-bob", "bob@example.test", "Bob", nil)
	provider.issuer = "https://evil.example"
	if u, _ := signIn(nil); ssoError(u) != "sso_invalid_request" {
		t.Fatalf("issuer: %s", u)
	}
	if scalar(`SELECT count(*) FROM users WHERE email = 'bob@example.test'`) != 0 {
		t.Fatal("refused sign-ins must not create accounts")
	}

	// A callback without the starting browser's cookie, a forged state and a replay are rejected.
	provider.set("sub-bob", "bob@example.test", "Bob", nil)
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	jar, _ := cookiejar.New(nil)
	starter := &http.Client{Jar: jar, CheckRedirect: noRedirect.CheckRedirect}
	res, _ := starter.Get(app.URL + "/api/auth/sso/start")
	res.Body.Close()
	res, _ = noRedirect.Get(res.Header.Get("Location"))
	res.Body.Close()
	callback := res.Header.Get("Location")
	res, _ = noRedirect.Get(callback) // no binding cookie
	if loc, _ := url.Parse(res.Header.Get("Location")); ssoError(loc) != "sso_invalid_request" {
		t.Fatalf("missing binding: %s", loc)
	}
	res, _ = starter.Get(callback) // the starting browser completes; the attempt above did not consume it
	if loc := res.Header.Get("Location"); loc != "/" {
		t.Fatalf("binding browser: %s", loc)
	}
	res, _ = starter.Get(callback) // replay
	if loc, _ := url.Parse(res.Header.Get("Location")); ssoError(loc) != "sso_invalid_request" {
		t.Fatalf("replay: %s", loc)
	}
	forged, _ := url.Parse(callback)
	q := forged.Query()
	q.Set("state", strings.Repeat("s", 43))
	forged.RawQuery = q.Encode()
	res, _ = starter.Get(forged.String())
	if loc, _ := url.Parse(res.Header.Get("Location")); ssoError(loc) != "sso_invalid_request" {
		t.Fatalf("forged state: %s", loc)
	}
	_, bob := signIn(nil)
	if bob == "" || scalar(`SELECT count(*) FROM workspaces`) != 3 {
		t.Fatal("bob could not sign in to the workspace created above")
	}

	// Hosted workspaces cannot store API tokens.
	body := call(app.URL, "POST", "/api/v1/connections", alice, "", map[string]any{"name": "Jira", "authType": "api_token",
		"site": "https://demo.atlassian.net", "email": "a@example.test", "token": strings.Repeat("x", 24)}, 422, nil)
	if !strings.Contains(body, "auth_method_not_available") {
		t.Fatalf("api token in hosted mode: %s", body)
	}

	// Operator API authentication.
	call(ops.URL, "GET", "/operator/v1/overview", "", "", nil, 401, nil)
	call(ops.URL, "GET", "/operator/v1/overview", "", strings.Repeat("x", 40), nil, 401, nil)
	var overview operator.Overview
	call(ops.URL, "GET", "/operator/v1/overview", "", operatorToken, nil, 200, &overview)
	today := time.Now().In(time.FixedZone("KST", 9*3600)).Format(time.DateOnly)
	if overview.Workspaces != 3 || overview.SSOUsers != 3 || overview.ActiveUsers7d != 3 || len(overview.SignupsDaily) != 7 ||
		overview.SignupsDaily[6] != (operator.DailyCount{Day: today, Count: 3}) || overview.Health.Status == "" {
		t.Fatalf("overview %+v", overview)
	}

	// Listing, search and paging.
	var page operator.WorkspacePage
	call(ops.URL, "GET", "/operator/v1/workspaces?q=bob%40example", "", operatorToken, nil, 200, &page)
	if len(page.Items) != 1 || page.Items[0].OwnerEmail != "bob@example.test" || page.Items[0].Members != 1 {
		t.Fatalf("search %+v", page.Items)
	}
	call(ops.URL, "GET", "/operator/v1/workspaces?q=%25", "", operatorToken, nil, 200, &page)
	if len(page.Items) != 0 {
		t.Fatalf("LIKE wildcards must be literal: %+v", page.Items)
	}
	if _, err := p.Exec(ctx, `INSERT INTO workspaces (name, timezone, created_at) SELECT 'Bulk ' || n, 'UTC', now() - make_interval(days => n) FROM generate_series(1, 50) n`); err != nil {
		t.Fatal(err)
	}
	call(ops.URL, "GET", "/operator/v1/workspaces", "", operatorToken, nil, 200, &page)
	var rest operator.WorkspacePage
	call(ops.URL, "GET", "/operator/v1/workspaces?cursor="+page.Next, "", operatorToken, nil, 200, &rest)
	if len(page.Items) != 50 || len(rest.Items) != 3 || rest.Next != "" || page.Items[0].ID == rest.Items[0].ID {
		t.Fatalf("paging %d + %d", len(page.Items), len(rest.Items))
	}
	call(ops.URL, "GET", "/operator/v1/workspaces?status=closed", "", operatorToken, nil, 422, nil)
	call(ops.URL, "GET", "/operator/v1/workspaces/not-a-uuid", "", operatorToken, nil, 404, nil)

	var detail operator.WorkspaceDetail
	call(ops.URL, "GET", "/operator/v1/workspaces/"+me.WorkspaceID, "", operatorToken, nil, 200, &detail)
	if len(detail.Members) != 1 || !detail.Members[0].SSO || detail.Members[0].Email != "alice@example.test" || detail.Members[0].LastLoginAt == nil ||
		detail.CreatedVia != "sso" || detail.Health.Status == "" {
		t.Fatalf("detail %+v", detail)
	}
	aliceID := detail.Members[0].UserID

	// The only Administrator cannot be demoted.
	call(ops.URL, "PUT", "/operator/v1/workspaces/"+me.WorkspaceID+"/members/"+aliceID, "", operatorToken, map[string]string{"role": "Viewer"}, 409, nil)
	call(ops.URL, "PUT", "/operator/v1/workspaces/"+me.WorkspaceID+"/members/"+aliceID, "", operatorToken, map[string]string{"role": "Owner"}, 422, nil)
	call(ops.URL, "PUT", "/operator/v1/workspaces/"+me.WorkspaceID+"/members/"+aliceID, "", operatorToken, map[string]string{"role": "Administrator"}, 204, nil)

	// A schedule in Alice's workspace, due now.
	var wf workflow.Workflow
	call(app.URL, "POST", "/api/v1/workflows", alice, "", map[string]any{"name": "Tick", "definition": json.RawMessage(`{"schemaVersion":1,"nodes":[{"id":"tick","type":"core.schedule","config":{"cron":"*/5 * * * *"}}],"edges":[]}`)}, 201, &wf)
	call(app.URL, "PUT", "/api/v1/workflows/"+wf.ID+"/activation", alice, "", map[string]any{"version": 1}, 200, nil)
	p.Exec(ctx, `UPDATE schedule_subscriptions SET next_run_at = now() - interval '1 second'`)

	// Suspension ends sessions, blocks sign-in and holds schedules until resumed.
	call(ops.URL, "POST", "/operator/v1/workspaces/"+me.WorkspaceID+"/suspend", "", operatorToken, map[string]string{"reason": "Unpaid invoice"}, 204, nil)
	call(app.URL, "GET", "/api/v1/auth/me", alice, "", nil, 401, nil)
	provider.set("sub-alice", "alice@example.test", "Alice", nil)
	if u, s := signIn(nil); ssoError(u) != "workspace_suspended" || s != "" {
		t.Fatalf("suspended sign-in: %s", u)
	}
	engine := schedule.New(p)
	if n, err := engine.RunDue(ctx, inserter); err != nil || n != 0 {
		t.Fatalf("suspended schedule ran: %d %v", n, err)
	}
	call(app.URL, "GET", "/api/v1/auth/me", bob, "", nil, 200, nil) // other tenants are unaffected
	call(ops.URL, "POST", "/operator/v1/workspaces/"+me.WorkspaceID+"/resume", "", operatorToken, nil, 204, nil)
	if n, err := engine.RunDue(ctx, inserter); err != nil || n != 1 {
		t.Fatalf("resumed schedule: %d %v", n, err)
	}
	if _, s := signIn(nil); s == "" {
		t.Fatal("sign-in after resumption failed")
	}
	if scalar(`SELECT count(*) FROM audit_logs WHERE actor = 'operator' AND workspace_id = $1`, me.WorkspaceID) != 3 {
		t.Fatal("operator actions must be audited")
	}

	// Disabling an account ends its sessions and blocks sign-in everywhere.
	var bobDetail operator.WorkspaceDetail
	call(ops.URL, "GET", "/operator/v1/workspaces?q=bob%40", "", operatorToken, nil, 200, &page)
	call(ops.URL, "GET", "/operator/v1/workspaces/"+page.Items[0].ID, "", operatorToken, nil, 200, &bobDetail)
	bobID := bobDetail.Members[0].UserID
	call(ops.URL, "POST", "/operator/v1/users/"+bobID+"/disable", "", operatorToken, nil, 204, nil)
	call(app.URL, "GET", "/api/v1/auth/me", bob, "", nil, 401, nil)
	provider.set("sub-bob", "bob@example.test", "Bob", nil)
	if u, _ := signIn(nil); ssoError(u) != "account_disabled" {
		t.Fatalf("disabled sign-in: %s", u)
	}
	call(ops.URL, "POST", "/operator/v1/users/"+bobID+"/enable", "", operatorToken, nil, 204, nil)
	if _, s := signIn(nil); s == "" {
		t.Fatal("sign-in after re-enabling failed")
	}
	call(ops.URL, "POST", "/operator/v1/users/00000000-0000-4000-8000-000000000000/disable", "", operatorToken, nil, 404, nil)

	var health system.Health
	call(ops.URL, "GET", "/operator/v1/health", "", operatorToken, nil, 200, &health)
	if len(health.Checks) != 6 {
		t.Fatalf("health %+v", health)
	}
	// No operator response may carry secrets.
	for _, path := range []string{"/operator/v1/overview", "/operator/v1/workspaces", "/operator/v1/workspaces/" + me.WorkspaceID} {
		if body := call(ops.URL, "GET", path, "", operatorToken, nil, 200, nil); strings.Contains(body, "password") || strings.Contains(body, "token_hash") {
			t.Fatalf("%s leaks secrets: %s", path, body)
		}
	}
}
