package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/accounts"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/operator"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// inbox is a Mailer that keeps messages in memory.
type inbox struct {
	mu   sync.Mutex
	mail []struct{ to, subject, body string }
}

func (b *inbox) Send(_ context.Context, to, subject, body string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mail = append(b.mail, struct{ to, subject, body string }{to, subject, body})
	return nil
}

func (b *inbox) count() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.mail) }

var linkPattern = regexp.MustCompile(`https?://\S+`)

var codePattern = regexp.MustCompile(`\b[0-9]{6}\b`)

// code returns the sign-in code in the newest message to the address.
func (b *inbox) code(t *testing.T, to string) string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.mail) - 1; i >= 0; i-- {
		if b.mail[i].to == to && strings.Contains(b.mail[i].subject, "Sign-in code") {
			return codePattern.FindString(b.mail[i].body)
		}
	}
	t.Fatalf("no sign-in code to %s", to)
	return ""
}

// last returns the link in the newest message to the address.
func (b *inbox) last(t *testing.T, to string) string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.mail) - 1; i >= 0; i-- {
		if b.mail[i].to == to {
			return linkPattern.FindString(b.mail[i].body)
		}
	}
	t.Fatalf("no mail to %s", to)
	return ""
}

// mockGoogle issues ID tokens for the configured claims.
type mockGoogle struct {
	mu         sync.Mutex
	srv        *httptest.Server
	claims     map[string]any
	deny       bool
	challenges map[string]string
	nonces     map[string]string
}

func newMockGoogle(t *testing.T) *mockGoogle {
	m := &mockGoogle{challenges: map[string]string{}, nonces: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != "google-client" || q.Get("code_challenge_method") != "S256" || q.Get("scope") != "openid email profile" || q.Get("nonce") == "" {
			t.Errorf("bad authorize request %s", r.URL.RawQuery)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		target, _ := url.Parse(q.Get("redirect_uri"))
		values := url.Values{"state": {q.Get("state")}}
		if m.deny {
			values.Set("error", "access_denied")
		} else {
			code := rand.Text()
			m.challenges[code], m.nonces[code] = q.Get("code_challenge"), q.Get("nonce")
			values.Set("code", code)
		}
		target.RawQuery = values.Encode()
		http.Redirect(w, r, target.String(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		m.mu.Lock()
		defer m.mu.Unlock()
		code := r.PostForm.Get("code")
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != m.challenges[code] || r.PostForm.Get("client_secret") != "google-secret" {
			w.WriteHeader(400)
			return
		}
		claims := map[string]any{"iss": "https://accounts.google.com", "aud": "google-client", "exp": time.Now().Add(time.Hour).Unix(), "nonce": m.nonces[code]}
		for k, v := range m.claims {
			claims[k] = v
		}
		delete(m.challenges, code)
		payload, _ := json.Marshal(claims)
		token := "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
		json.NewEncoder(w).Encode(map[string]any{"id_token": token, "access_token": "x", "token_type": "Bearer"})
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockGoogle) set(claims map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deny, m.claims = false, claims
}

func TestAccountsAndOperator(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	mail := &inbox{}
	google := newMockGoogle(t)
	inserter, _ := queue.Inserter(p)
	store := auth.NewStore(p)
	rawKey := sha256.Sum256([]byte("accounts-test-key"))
	key, _ := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	connections := connection.New(p, key, jira.NewClient(http.DefaultTransport))
	app := httptest.NewUnstartedServer(nil)
	app.Start()
	defer app.Close()
	cfg := &accounts.Config{
		PublicURL: app.URL, TermsURL: "https://example.test/terms", PrivacyURL: "https://example.test/privacy",
		TermsVersion: "2026-11", PrivacyVersion: "2026-11", Timezone: "Asia/Seoul",
		Google: &accounts.GoogleConfig{ClientID: "google-client", ClientSecret: "google-secret", AuthURL: google.srv.URL + "/auth", TokenURL: google.srv.URL + "/token"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	service := accounts.New(cfg, p, store, mail, nil)
	app.Config.Handler = server.New(store, web.Assets(), false, connections, workflow.New(p, inserter), polling.NewManager(p, nil, inserter), server.WithAccounts(service), server.WithClientIPHeader("X-Test-Client"))
	operatorToken := strings.Repeat("t", 40)
	ops := httptest.NewServer(operator.Handler(operator.New(p, system.New(p, false)), operatorToken))
	defer ops.Close()

	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// Each request appears to come from its own client, as through the reverse proxy.
	var clients int
	var clientsMu sync.Mutex
	client := func(req *http.Request) {
		clientsMu.Lock()
		defer clientsMu.Unlock()
		clients++
		req.Header.Set("X-Test-Client", "198.51.100."+strconv.Itoa(clients%250+1))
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
		client(req)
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
	api := func(method, path, cookie string, body any, want int, out any) string {
		t.Helper()
		return call(app.URL, method, path, cookie, "", body, want, out)
	}
	session := func(res *http.Response) string {
		for _, c := range res.Cookies() {
			if c.Name == "brightflow_session" && c.MaxAge > 0 {
				return c.Value
			}
		}
		return ""
	}
	// open follows an emailed link without following the final redirect.
	open := func(link string) (string, string) {
		t.Helper()
		res, err := (&http.Client{CheckRedirect: noRedirect}).Get(link)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.Header.Get("Location"), session(res)
	}
	login := func(email, password string, want int) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "POST", app.URL+"/api/v1/auth/login", strings.NewReader(`{"email":"`+email+`","password":"`+password+`"}`))
		req.Header.Set("Content-Type", "application/json")
		client(req)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if want == 204 {
			// Password sign-ins finish with the code emailed to the account.
			var started struct{ Challenge string }
			if res.StatusCode != 202 || json.NewDecoder(res.Body).Decode(&started) != nil || started.Challenge == "" {
				t.Fatalf("login %s: got %d, want a code challenge", email, res.StatusCode)
			}
			body, _ := json.Marshal(map[string]string{"challenge": started.Challenge, "code": mail.code(t, email)})
			req, _ = http.NewRequestWithContext(ctx, "POST", app.URL+"/api/v1/auth/login/code", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			client(req)
			if res, err = http.DefaultClient.Do(req); err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
		}
		if res.StatusCode != want {
			t.Fatalf("login %s: got %d want %d", email, res.StatusCode, want)
		}
		return session(res)
	}
	googleSignIn := func(accept bool) (*url.URL, string) {
		t.Helper()
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar}
		start := app.URL + "/api/auth/google/start"
		if accept {
			start += "?accept=1"
		}
		res, err := client.Get(start)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		appURL, _ := url.Parse(app.URL)
		for _, c := range jar.Cookies(appURL) {
			if c.Name == "brightflow_session" {
				return res.Request.URL, c.Value
			}
		}
		return res.Request.URL, ""
	}
	scalar := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var options accounts.Status
	api("GET", "/api/v1/auth/options", "", nil, 200, &options)
	if !options.Signup || !options.Email || !options.Google || !options.PasswordReset || options.TermsVersion != "2026-11" {
		t.Fatalf("options %+v", options)
	}

	// Email sign-up and verification.
	signup := map[string]string{"name": "Alice", "email": "Alice@Example.test", "password": "correct horse battery", "termsVersion": "2026-11", "privacyVersion": "2026-11"}
	api("POST", "/api/v1/auth/signup", "", map[string]string{"name": "A", "email": "a@example.test", "password": "short", "termsVersion": "2026-11", "privacyVersion": "2026-11"}, 422, nil)
	stale := map[string]string{}
	for k, v := range signup {
		stale[k] = v
	}
	stale["termsVersion"] = "2026-01"
	api("POST", "/api/v1/auth/signup", "", stale, 422, nil)
	api("POST", "/api/v1/auth/signup", "", signup, 202, nil)
	first := mail.last(t, "alice@example.test")
	login("alice@example.test", signup["password"], 403) // not verified yet
	api("POST", "/api/v1/auth/verification", "", map[string]string{"email": "alice@example.test"}, 202, nil)
	link := mail.last(t, "alice@example.test")
	if link == first || !strings.HasPrefix(link, app.URL+"/api/auth/verify?token=") {
		t.Fatalf("verification link %q", link)
	}
	loc, alice := open(link)
	if loc != "/?verified=1" || alice == "" {
		t.Fatalf("verification: %s", loc)
	}
	// Earlier links stay valid until one is used, then all of them expire.
	if loc, _ := open(first); loc != "/?auth_error=link_invalid" {
		t.Fatalf("earlier link after verification: %s", loc)
	}
	if loc, _ := open(link); loc != "/?auth_error=link_invalid" {
		t.Fatalf("reused link: %s", loc)
	}
	var me auth.Identity
	api("GET", "/api/v1/auth/me", alice, nil, 200, &me)
	if me.Email != "alice@example.test" || me.Role != "Administrator" || me.Workspace != "Alice's workspace" || me.Timezone != "Asia/Seoul" {
		t.Fatalf("identity %+v", me)
	}
	before := mail.count()
	api("POST", "/api/v1/auth/signup", "", signup, 202, nil) // already verified: same answer, no mail
	if mail.count() != before || scalar(`SELECT count(*) FROM users`) != 1 {
		t.Fatal("signing up twice must not send mail or create accounts")
	}
	login("alice@example.test", signup["password"], 204)
	before = mail.count() // the sign-in code

	// Password reset ends every session; unknown addresses get the same answer and no mail.
	api("POST", "/api/v1/auth/password-reset", "", map[string]string{"email": "nobody@example.test"}, 202, nil)
	if mail.count() != before {
		t.Fatal("reset for an unknown address sent mail")
	}
	api("POST", "/api/v1/auth/password-reset", "", map[string]string{"email": "alice@example.test"}, 202, nil)
	reset := mail.last(t, "alice@example.test")
	token := strings.TrimPrefix(reset, app.URL+"/?reset=")
	api("POST", "/api/v1/auth/password-reset/confirm", "", map[string]string{"token": token, "password": "short"}, 422, nil)
	api("POST", "/api/v1/auth/password-reset/confirm", "", map[string]string{"token": token, "password": "a new long password"}, 204, nil)
	api("POST", "/api/v1/auth/password-reset/confirm", "", map[string]string{"token": token, "password": "a new long password"}, 410, nil)
	api("GET", "/api/v1/auth/me", alice, nil, 401, nil)
	login("alice@example.test", signup["password"], 401)
	alice = login("alice@example.test", "a new long password", 204)
	// At most three reset emails per hour.
	before = mail.count()
	for range 4 {
		api("POST", "/api/v1/auth/password-reset", "", map[string]string{"email": "alice@example.test"}, 202, nil)
	}
	if mail.count()-before != 2 { // one of the three was already used above
		t.Fatalf("reset emails in an hour: %d", mail.count()-before)
	}

	// Google sign-in: terms are needed for a new account; addresses are never linked.
	google.set(map[string]any{"sub": "g-bob", "email": "bob@example.test", "email_verified": true, "name": "Bob"})
	if u, s := googleSignIn(false); u.Query().Get("auth_error") != "terms_required" || s != "" {
		t.Fatalf("google without terms: %s", u)
	}
	u, bob := googleSignIn(true)
	if u.Path != "/" || bob == "" {
		t.Fatalf("google sign-up: %s", u)
	}
	if _, again := googleSignIn(false); again == "" || scalar(`SELECT count(*) FROM workspaces`) != 2 {
		t.Fatal("returning Google account must reuse its workspace")
	}
	google.set(map[string]any{"sub": "g-other", "email": "alice@example.test", "email_verified": true, "name": "Mallory"})
	if u, _ := googleSignIn(true); u.Query().Get("auth_error") != "email_in_use" {
		t.Fatalf("email in use: %s", u)
	}
	google.set(map[string]any{"sub": "g-carol", "email": "carol@example.test", "email_verified": false})
	if u, _ := googleSignIn(true); u.Query().Get("auth_error") != "auth_failed" {
		t.Fatalf("unverified Google email: %s", u)
	}
	google.set(map[string]any{"sub": "g-carol", "email": "carol@example.test", "email_verified": true, "aud": "someone-else"})
	if u, _ := googleSignIn(true); u.Query().Get("auth_error") != "auth_failed" {
		t.Fatalf("wrong audience: %s", u)
	}
	google.set(map[string]any{"sub": "g-carol", "email": "carol@example.test", "email_verified": true, "nonce": "replayed"})
	if u, _ := googleSignIn(true); u.Query().Get("auth_error") != "auth_failed" {
		t.Fatalf("wrong nonce: %s", u)
	}
	google.deny = true
	if u, _ := googleSignIn(true); u.Query().Get("auth_error") != "access_denied" {
		t.Fatalf("denied: %s", u)
	}
	// A callback opened in a browser that did not start the sign-in is refused.
	google.set(map[string]any{"sub": "g-carol", "email": "carol@example.test", "email_verified": true})
	res, _ := (&http.Client{CheckRedirect: noRedirect}).Get(app.URL + "/api/auth/google/start?accept=1")
	res.Body.Close()
	res, _ = (&http.Client{CheckRedirect: noRedirect}).Get(res.Header.Get("Location"))
	res.Body.Close()
	res, _ = (&http.Client{CheckRedirect: noRedirect}).Get(res.Header.Get("Location"))
	res.Body.Close()
	if loc := res.Header.Get("Location"); loc != "/?auth_error=auth_failed" {
		t.Fatalf("callback without binding: %s", loc)
	}
	if scalar(`SELECT count(*) FROM users WHERE email = 'carol@example.test'`) != 0 {
		t.Fatal("refused sign-ins must not create accounts")
	}

	// Account settings.
	var account accounts.Account
	api("GET", "/api/v1/account", bob, nil, 200, &account)
	if account.HasPassword || !account.Google || account.Email != "bob@example.test" {
		t.Fatalf("google account %+v", account)
	}
	if account.TermsVersion != "2026-11" || account.PrivacyVersion != "2026-11" || account.PoliciesAcceptedAt == nil || time.Since(*account.PoliciesAcceptedAt) > time.Hour {
		t.Fatalf("accepted policies %+v", account)
	}
	api("PUT", "/api/v1/account", alice, map[string]string{"name": "Alice Kim"}, 204, nil)
	api("POST", "/api/v1/account/password", alice, map[string]string{"current": "wrong password!", "password": "another long password"}, 403, nil)
	// Changing the password ends every other session and renews the caller's.
	elsewhere := login("alice@example.test", "a new long password", 204)
	req, _ := http.NewRequestWithContext(ctx, "POST", app.URL+"/api/v1/account/password", strings.NewReader(`{"current":"a new long password","password":"another long password"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: alice})
	client(req)
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 204 {
		t.Fatalf("change password: %v %v", res, err)
	}
	res.Body.Close()
	renewed := session(res)
	api("GET", "/api/v1/auth/me", elsewhere, nil, 401, nil)
	api("GET", "/api/v1/auth/me", alice, nil, 401, nil)
	api("GET", "/api/v1/auth/me", renewed, nil, 200, nil)
	alice = renewed
	login("alice@example.test", "another long password", 204)

	// Internal-use-only connection methods can be refused.
	connections.RefuseInternalAuth = true
	jiraInput := map[string]any{"name": "Jira", "authType": "api_token", "site": "https://demo.atlassian.net", "email": "a@example.test", "token": strings.Repeat("x", 24)}
	if body := api("POST", "/api/v1/connections", bob, jiraInput, 422, nil); !strings.Contains(body, "auth_method_not_available") {
		t.Fatalf("api token: %s", body)
	}
	connections.RefuseInternalAuth = false

	// Operator API.
	call(ops.URL, "GET", "/operator/v1/overview", "", "", nil, 401, nil)
	call(ops.URL, "GET", "/operator/v1/overview", "", strings.Repeat("x", 40), nil, 401, nil)
	var overview operator.Overview
	call(ops.URL, "GET", "/operator/v1/overview", "", operatorToken, nil, 200, &overview)
	today := time.Now().In(time.FixedZone("KST", 9*3600)).Format(time.DateOnly)
	if overview.Workspaces != 2 || overview.Users != 2 || len(overview.SignupsDaily) != 7 || overview.SignupsDaily[6] != (operator.DailyCount{Day: today, Count: 2}) {
		t.Fatalf("overview %+v", overview)
	}
	var page operator.WorkspacePage
	call(ops.URL, "GET", "/operator/v1/workspaces?q=bob%40example", "", operatorToken, nil, 200, &page)
	if len(page.Items) != 1 || page.Items[0].OwnerEmail != "bob@example.test" || page.Items[0].CreatedVia != "google" {
		t.Fatalf("search %+v", page.Items)
	}
	call(ops.URL, "GET", "/operator/v1/workspaces?q=%25", "", operatorToken, nil, 200, &page)
	if len(page.Items) != 0 {
		t.Fatalf("LIKE wildcards must be literal: %+v", page.Items)
	}
	call(ops.URL, "GET", "/operator/v1/workspaces?status=closed", "", operatorToken, nil, 422, nil)
	var detail operator.WorkspaceDetail
	call(ops.URL, "GET", "/operator/v1/workspaces/"+me.WorkspaceID, "", operatorToken, nil, 200, &detail)
	if len(detail.Members) != 1 || detail.Members[0].Name != "Alice Kim" || detail.CreatedVia != "signup" || detail.Health.Status == "" {
		t.Fatalf("detail %+v", detail)
	}
	aliceID := detail.Members[0].UserID
	call(ops.URL, "PUT", "/operator/v1/workspaces/"+me.WorkspaceID+"/members/"+aliceID, "", operatorToken, map[string]string{"role": "Viewer"}, 409, nil)
	call(ops.URL, "PUT", "/operator/v1/workspaces/"+me.WorkspaceID+"/members/"+aliceID, "", operatorToken, map[string]string{"role": "Owner"}, 422, nil)

	// Suspension ends sessions, blocks sign-in and holds schedules until resumed.
	var wf workflow.Workflow
	api("POST", "/api/v1/workflows", alice, map[string]any{"name": "Tick", "definition": json.RawMessage(`{"schemaVersion":1,"nodes":[{"id":"tick","type":"core.schedule","config":{"cron":"*/5 * * * *"}}],"edges":[]}`)}, 201, &wf)
	api("PUT", "/api/v1/workflows/"+wf.ID+"/activation", alice, map[string]any{"version": 1}, 200, nil)
	p.Exec(ctx, `UPDATE schedule_subscriptions SET next_run_at = now() - interval '1 second'`)
	call(ops.URL, "POST", "/operator/v1/workspaces/"+me.WorkspaceID+"/suspend", "", operatorToken, map[string]string{"reason": "Unpaid invoice"}, 204, nil)
	api("GET", "/api/v1/auth/me", alice, nil, 401, nil)
	login("alice@example.test", "another long password", 403)
	engine := schedule.New(p, quota.Limits{})
	if n, err := engine.RunDue(ctx, inserter); err != nil || n != 0 {
		t.Fatalf("suspended schedule ran: %d %v", n, err)
	}
	api("GET", "/api/v1/auth/me", bob, nil, 200, nil)
	call(ops.URL, "POST", "/operator/v1/workspaces/"+me.WorkspaceID+"/resume", "", operatorToken, nil, 204, nil)
	if n, err := engine.RunDue(ctx, inserter); err != nil || n != 1 {
		t.Fatalf("resumed schedule: %d %v", n, err)
	}
	alice = login("alice@example.test", "another long password", 204)
	if scalar(`SELECT count(*) FROM audit_logs WHERE actor = 'operator' AND workspace_id = $1`, me.WorkspaceID) != 2 {
		t.Fatal("operator actions must be audited")
	}

	// Disabled accounts cannot sign in by password or Google.
	call(ops.URL, "GET", "/operator/v1/workspaces?q=bob%40", "", operatorToken, nil, 200, &page)
	call(ops.URL, "GET", "/operator/v1/workspaces/"+page.Items[0].ID, "", operatorToken, nil, 200, &detail)
	bobID := detail.Members[0].UserID
	call(ops.URL, "POST", "/operator/v1/users/"+bobID+"/disable", "", operatorToken, nil, 204, nil)
	api("GET", "/api/v1/auth/me", bob, nil, 401, nil)
	google.set(map[string]any{"sub": "g-bob", "email": "bob@example.test", "email_verified": true, "name": "Bob"})
	if u, _ := googleSignIn(false); u.Query().Get("auth_error") != "account_disabled" {
		t.Fatalf("disabled Google sign-in: %s", u)
	}
	call(ops.URL, "POST", "/operator/v1/users/"+bobID+"/enable", "", operatorToken, nil, 204, nil)
	_, bob = googleSignIn(false)
	if bob == "" {
		t.Fatal("sign-in after re-enabling failed")
	}

	// Deleting an account removes its workspace and everything in it.
	api("POST", "/api/v1/connections", alice, jiraInput, 201, nil)
	api("POST", "/api/v1/account/delete", bob, map[string]string{"confirm": "someone@example.test"}, 422, nil)
	api("POST", "/api/v1/account/delete", alice, map[string]string{"password": "wrong password!"}, 403, nil)
	api("POST", "/api/v1/account/delete", alice, map[string]string{"password": "another long password"}, 204, nil)
	api("GET", "/api/v1/auth/me", alice, nil, 401, nil)
	for _, table := range []string{"workflows", "workflow_versions", "workflow_executions", "connections", "schedule_subscriptions", "workspace_members", "audit_logs"} {
		if n := scalar(`SELECT count(*) FROM `+table+` WHERE workspace_id = $1`, me.WorkspaceID); n != 0 {
			t.Fatalf("%s keeps %d rows of the deleted workspace", table, n)
		}
	}
	if scalar(`SELECT count(*) FROM credentials`) != 0 || scalar(`SELECT count(*) FROM users WHERE email = 'alice@example.test'`) != 0 {
		t.Fatal("credentials or the account survived deletion")
	}
	api("POST", "/api/v1/account/delete", bob, map[string]string{"confirm": "BOB@example.test"}, 204, nil)
	if scalar(`SELECT count(*) FROM users`) != 0 || scalar(`SELECT count(*) FROM user_identities`) != 0 || scalar(`SELECT count(*) FROM workspaces`) != 0 {
		t.Fatal("Google account deletion left rows behind")
	}
	// The address can sign up again afterwards.
	api("POST", "/api/v1/auth/signup", "", signup, 202, nil)

	// Account pre-hijacking: someone signs up first with another person's
	// address and their own password. When the owner signs up and opens their
	// link, the owner's password applies and the earlier password and link are void.
	squat := map[string]string{"name": "Mallory", "email": "dave@example.test", "password": "mallory chose this", "termsVersion": "2026-11", "privacyVersion": "2026-11"}
	api("POST", "/api/v1/auth/signup", "", squat, 202, nil)
	mallorysLink := mail.last(t, "dave@example.test")
	owner := map[string]string{"name": "Dave", "email": "dave@example.test", "password": "dave chose this one", "termsVersion": "2026-11", "privacyVersion": "2026-11"}
	api("POST", "/api/v1/auth/signup", "", owner, 202, nil)
	davesLink := mail.last(t, "dave@example.test")
	if loc, s := open(davesLink); loc != "/?verified=1" || s == "" {
		t.Fatalf("owner verification: %s", loc)
	}
	login("dave@example.test", squat["password"], 401)
	login("dave@example.test", owner["password"], 204)

	// The sign-in code: five wrong codes end the attempt, a code belongs to
	// its own attempt, and expired codes do not work.
	startCode := func() string {
		t.Helper()
		var started struct{ Challenge, Verification string }
		api("POST", "/api/v1/auth/login", "", map[string]string{"email": "dave@example.test", "password": owner["password"]}, 202, &started)
		if started.Verification != "email" || started.Challenge == "" {
			t.Fatalf("no code challenge: %+v", started)
		}
		return started.Challenge
	}
	codeTry := func(challenge, code string, want int, reason string) {
		t.Helper()
		if body := api("POST", "/api/v1/auth/login/code", "", map[string]string{"challenge": challenge, "code": code}, want, nil); !strings.Contains(body, reason) {
			t.Fatalf("code %s: %s, want %s", code, body, reason)
		}
	}
	attempt := startCode()
	firstCode := mail.code(t, "dave@example.test")
	wrong := "000000"
	if firstCode == wrong {
		wrong = "111111"
	}
	for range 4 {
		codeTry(attempt, wrong, 401, "login_code_invalid")
	}
	codeTry(attempt, wrong, 401, "login_code_invalid")
	codeTry(attempt, firstCode, 401, "login_code_expired")
	second := startCode()
	secondCode := mail.code(t, "dave@example.test")
	if secondCode != firstCode {
		codeTry(second, firstCode, 401, "login_code_invalid")
	}
	codeTry("not-a-challenge", secondCode, 401, "login_code_expired")
	if _, err := p.Exec(ctx, `UPDATE login_codes SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	codeTry(second, secondCode, 401, "login_code_expired")
	if scalar(`SELECT count(*) FROM login_codes WHERE code_hash = $1`, []byte(secondCode)) != 0 {
		t.Fatal("a sign-in code was stored in plain text")
	}
	// An account can request a limited number of codes.
	var dave string
	if err := p.QueryRow(ctx, `SELECT id FROM users WHERE email = 'dave@example.test'`).Scan(&dave); err != nil {
		t.Fatal(err)
	}
	limited := false
	for range 12 {
		if _, err := service.StartLoginCode(ctx, dave, "", "dave@example.test"); errors.Is(err, accounts.ErrLoginCodeLimit) {
			limited = true
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if !limited || scalar(`SELECT count(*) FROM login_codes l JOIN users u ON u.id = l.user_id WHERE u.email = 'dave@example.test' AND l.created_at > now() - interval '15 minutes'`) != 10 {
		t.Fatal("sign-in codes were not limited to ten per 15 minutes")
	}
	if loc, _ := open(mallorysLink); loc != "/?auth_error=link_invalid" {
		t.Fatalf("squatter's link after verification: %s", loc)
	}
	// The same when the other sign-up comes after the owner's: the owner's own
	// (earlier) link is still valid and applies the owner's password.
	owner["email"], squat["email"] = "frank@example.test", "frank@example.test"
	api("POST", "/api/v1/auth/signup", "", owner, 202, nil)
	franksLink := mail.last(t, "frank@example.test")
	api("POST", "/api/v1/auth/signup", "", squat, 202, nil)
	if loc, _ := open(franksLink); loc != "/?verified=1" {
		t.Fatalf("owner's earlier link: %s", loc)
	}
	login("frank@example.test", squat["password"], 401)
	login("frank@example.test", owner["password"], 204)
	// An unverified account does not block the address owner's Google sign-up.
	squat["email"] = "erin@example.test"
	api("POST", "/api/v1/auth/signup", "", squat, 202, nil)
	erinsSquatLink := mail.last(t, "erin@example.test")
	google.set(map[string]any{"sub": "g-erin", "email": "erin@example.test", "email_verified": true, "name": "Erin"})
	if u, s := googleSignIn(true); u.Path != "/" || s == "" {
		t.Fatalf("google sign-up over an unverified account: %s", u)
	}
	if scalar(`SELECT count(*) FROM users u JOIN user_identities i ON i.user_id = u.id WHERE u.email = 'erin@example.test' AND u.password_hash IS NULL`) != 1 {
		t.Fatal("the unverified account was not replaced")
	}
	login("erin@example.test", squat["password"], 401)
	if loc, _ := open(erinsSquatLink); loc != "/?auth_error=link_invalid" {
		t.Fatalf("link of the replaced account: %s", loc)
	}

	// Sign-up is closed until the policies are configured.
	closed := httptest.NewServer(server.New(store, web.Assets(), false, nil, nil, nil,
		server.WithAccounts(accounts.New(&accounts.Config{PublicURL: app.URL, Timezone: "UTC"}, p, store, mail, nil))))
	defer closed.Close()
	if body := call(closed.URL, "GET", "/api/v1/auth/options", "", "", nil, 200, nil); !strings.Contains(body, `"signup":false`) {
		t.Fatalf("closed options: %s", body)
	}
	call(closed.URL, "POST", "/api/v1/auth/signup", "", "", signup, 403, nil)
}
