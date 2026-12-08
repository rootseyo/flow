package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/accounts"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// clientAddresses gives every request its own client address, so that the
// per-client sign-in limit does not interfere with the scenario.
type clientAddresses struct{ n atomic.Int32 }

func (c *clientAddresses) RoundTrip(r *http.Request) (*http.Response, error) {
	n := c.n.Add(1)
	r = r.Clone(r.Context())
	r.Header.Set("X-Real-IP", fmt.Sprintf("10.9.%d.%d", n/250, n%250+1))
	return http.DefaultTransport.RoundTrip(r)
}

// TestAccountLinkingAndEmailChange covers linking Google to a password
// account (matching address only, subject not used elsewhere), unlinking, and
// changing the email address through a link sent to the new address (ADR 0020).
func TestAccountLinkingAndEmailChange(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	mail := &inbox{}
	google := newMockGoogle(t)
	inserter, _ := queue.Inserter(p)
	store := auth.NewStore(p)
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
	app.Config.Handler = server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), polling.NewManager(p, nil, inserter),
		server.WithAccounts(accounts.New(cfg, p, store, mail, nil)), server.WithClientIPHeader("X-Real-IP"))
	const password = "a long enough password"
	for _, a := range []string{"alice@example.test", "carol@example.test"} {
		if err := store.CreateAccount(ctx, a, password, "Own", "UTC"); err != nil {
			t.Fatal(err)
		}
	}
	// These accounts stand for customers who accepted the published policies.
	if _, err := p.Exec(ctx, `UPDATE users SET terms_version = '2026-11', privacy_version = '2026-11'`); err != nil {
		t.Fatal(err)
	}
	addresses := &clientAddresses{}
	plain := &http.Client{Transport: addresses}
	appURL, _ := url.Parse(app.URL)

	type result struct {
		status int
		body   string
		cookie string
	}
	send := func(method, path, cookie string, body any) result {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			reader = bytes.NewReader(data)
		}
		req, _ := http.NewRequestWithContext(ctx, method, app.URL+"/api/v1/"+path, reader)
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: cookie})
		}
		res, err := plain.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		out := result{status: res.StatusCode, body: string(data)}
		for _, c := range res.Cookies() {
			if c.Name == "brightflow_session" && c.MaxAge > 0 {
				out.cookie = c.Value
			}
		}
		return out
	}
	expect := func(r result, status int, contains string) result {
		t.Helper()
		if r.status != status || !strings.Contains(r.body, contains) {
			t.Fatalf("got %d %s, want %d containing %q", r.status, r.body, status, contains)
		}
		return r
	}
	login := func(email string) string {
		t.Helper()
		started := expect(send("POST", "auth/login", "", map[string]string{"email": email, "password": password}), 202, "challenge")
		var challenge struct{ Challenge string }
		_ = json.Unmarshal([]byte(started.body), &challenge)
		return expect(send("POST", "auth/login/code", "", map[string]string{"challenge": challenge.Challenge, "code": mail.code(t, email)}), 204, "").cookie
	}
	account := func(cookie string) accounts.Account {
		t.Helper()
		var a accounts.Account
		json.Unmarshal([]byte(expect(send("GET", "account", cookie, nil), 200, "").body), &a)
		return a
	}
	// browser follows a flow in a cookie jar and returns where it landed and its session.
	browser := func(session string) (*http.Client, *cookiejar.Jar) {
		jar, _ := cookiejar.New(nil)
		if session != "" {
			jar.SetCookies(appURL, []*http.Cookie{{Name: "brightflow_session", Value: session, Path: "/"}})
		}
		return &http.Client{Jar: jar, Transport: addresses}, jar
	}
	landed := func(res *http.Response, err error) url.Values {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.Request.URL.Query()
	}
	// link runs the account-settings flow: POST, then follow the returned URL through Google.
	link := func(session string, claims map[string]any) url.Values {
		t.Helper()
		google.set(claims)
		client, _ := browser(session)
		req, _ := http.NewRequestWithContext(ctx, "POST", app.URL+"/api/v1/account/google", nil)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var start struct{ URL string }
		json.NewDecoder(res.Body).Decode(&start)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.HasPrefix(start.URL, google.srv.URL+"/auth?") {
			t.Fatalf("link start %d %q", res.StatusCode, start.URL)
		}
		return landed(client.Get(start.URL))
	}
	googleSignIn := func(claims map[string]any) (url.Values, string) {
		t.Helper()
		google.set(claims)
		client, jar := browser("")
		where := landed(client.Get(app.URL + "/api/auth/google/start?accept=1"))
		for _, c := range jar.Cookies(appURL) {
			if c.Name == "brightflow_session" {
				return where, c.Value
			}
		}
		return where, ""
	}

	alice, carol := login("alice@example.test"), login("carol@example.test")
	aliceGoogle := map[string]any{"sub": "g-alice", "email": "Alice@example.test", "email_verified": true, "name": "Alice"}

	// Before linking, Google sign-in with alice's address is refused: no automatic linking.
	if where, _ := googleSignIn(aliceGoogle); where.Get("auth_error") != "email_in_use" {
		t.Fatalf("Google sign-in before linking: %v", where)
	}
	// Only the Google account with the same address can be linked.
	if where := link(alice, map[string]any{"sub": "g-other", "email": "other@example.test", "email_verified": true}); where.Get("account_error") != "google_email_mismatch" {
		t.Fatalf("mismatched link: %v", where)
	}
	if where := link(alice, aliceGoogle); where.Get("account") != "google_linked" {
		t.Fatalf("link: %v", where)
	}
	if a := account(alice); !a.Google || !a.HasPassword {
		t.Fatalf("after link %+v", a)
	}
	expect(send("POST", "account/google", alice, nil), 409, "google_already_linked")
	where, session := googleSignIn(aliceGoogle)
	if where.Get("auth_error") != "" || session == "" {
		t.Fatalf("Google sign-in after linking: %v", where)
	}
	if id, err := store.Me(ctx, session); err != nil || id.Email != "alice@example.test" {
		t.Fatalf("Google session %+v %v", id, err)
	}
	// A subject linked to one account cannot be linked to another.
	if where := link(carol, map[string]any{"sub": "g-alice", "email": "carol@example.test", "email_verified": true}); where.Get("account_error") != "google_in_use" {
		t.Fatalf("subject reuse: %v", where)
	}
	// The binding cookie must come back: a link started in another browser does nothing.
	google.set(map[string]any{"sub": "g-carol", "email": "carol@example.test", "email_verified": true})
	var start struct{ URL string }
	json.Unmarshal([]byte(expect(send("POST", "account/google", carol, nil), 200, "").body), &start)
	stranger, _ := browser("")
	if where := landed(stranger.Get(start.URL)); where.Get("auth_error") != "auth_failed" || account(carol).Google {
		t.Fatalf("link without binding: %v", where)
	}

	// Unlinking needs the password.
	expect(send("POST", "account/google/unlink", alice, map[string]string{"password": "wrong password here"}), 403, "wrong_password")
	expect(send("POST", "account/google/unlink", alice, map[string]string{"password": password}), 204, "")
	if account(alice).Google {
		t.Fatal("Google still linked")
	}

	// A Google-only account cannot unlink or change its address without a password.
	_, dave := googleSignIn(map[string]any{"sub": "g-dave", "email": "dave@example.test", "email_verified": true, "name": "Dave"})
	expect(send("POST", "account/google/unlink", dave, map[string]string{"password": ""}), 409, "password_required")
	expect(send("POST", "account/email", dave, map[string]string{"email": "dave2@example.test", "password": ""}), 409, "password_required")

	// Email change.
	expect(send("POST", "account/email", alice, map[string]string{"email": "alice2@example.test", "password": "wrong password here"}), 403, "wrong_password")
	expect(send("POST", "account/email", alice, map[string]string{"email": "ALICE@example.test", "password": password}), 422, "same_email")
	before := mail.count()
	expect(send("POST", "account/email", alice, map[string]string{"email": "dave@example.test", "password": password}), 202, "")
	if mail.count() != before {
		t.Fatal("an address of another account was mailed")
	}
	expect(send("POST", "auth/password-reset", "", map[string]string{"email": "alice@example.test"}), 202, "")
	reset := mail.last(t, "alice@example.test")
	expect(send("POST", "account/email", alice, map[string]string{"email": "Alice2@example.test", "password": password}), 202, "")
	change := mail.last(t, "alice2@example.test")
	if !strings.HasPrefix(change, app.URL+"/api/auth/email?token=") {
		t.Fatalf("change link %q", change)
	}
	if account(alice).Email != "alice@example.test" {
		t.Fatal("address changed before the link was opened")
	}
	if where := landed(plain.Get(change)); where.Get("account") != "email_changed" {
		t.Fatalf("change: %v", where)
	}
	if where := landed(plain.Get(change)); where.Get("account_error") != "link_invalid" {
		t.Fatalf("second use: %v", where)
	}
	if a := account(alice); a.Email != "alice2@example.test" {
		t.Fatalf("after change %+v", a)
	}
	if notice := mail.mail[len(mail.mail)-1]; notice.to != "alice@example.test" || !strings.Contains(notice.body, "alice2@example.test") {
		t.Fatalf("previous address not told: %+v", notice)
	}
	// The reset link sent to the previous address no longer works.
	resetToken, _ := url.Parse(reset)
	expect(send("POST", "auth/password-reset/confirm", "", map[string]string{"token": resetToken.Query().Get("reset"), "password": "another long password"}), 410, "link_invalid")
	login("alice2@example.test")
	expect(send("POST", "auth/login", "", map[string]string{"email": "alice@example.test", "password": password}), 401, "")

	// An address taken between the request and the link is refused when the link is opened.
	expect(send("POST", "account/email", carol, map[string]string{"email": "erin@example.test", "password": password}), 202, "")
	taken := mail.last(t, "erin@example.test")
	googleSignIn(map[string]any{"sub": "g-erin", "email": "erin@example.test", "email_verified": true})
	if where := landed(plain.Get(taken)); where.Get("account_error") != "email_in_use" || account(carol).Email != "carol@example.test" {
		t.Fatalf("taken address: %v", where)
	}
}
