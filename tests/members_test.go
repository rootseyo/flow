package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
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

// TestMembersAndInvitations covers inviting into an existing workspace,
// accepting by sign-up, Google and an existing account, the address check,
// roles with the last-Administrator guard, removal, leaving and switching.
func TestMembersAndInvitations(t *testing.T) {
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
		server.WithAccounts(accounts.New(cfg, p, store, mail, nil)))
	const password = "a long enough password"
	for _, a := range []struct{ email, workspace string }{{"alice@example.test", "Team"}, {"carol@example.test", "Carol's own"}, {"dave@example.test", "Dave's own"}} {
		if err := store.CreateAccount(ctx, a.email, password, a.workspace, "UTC"); err != nil {
			t.Fatal(err)
		}
	}
	// Carol and Dave accepted the published policies; Alice's account was made
	// by the operator and has accepted none yet.
	if _, err := p.Exec(ctx, `UPDATE users SET terms_version = '2026-11', privacy_version = '2026-11' WHERE email <> 'alice@example.test'`); err != nil {
		t.Fatal(err)
	}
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
		res, err := http.DefaultClient.Do(req)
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
	me := func(cookie string) auth.Identity {
		t.Helper()
		var id auth.Identity
		json.Unmarshal([]byte(expect(send("GET", "auth/me", cookie, nil), 200, "").body), &id)
		return id
	}
	invite := func(cookie, email, role string) accounts.Invitation {
		t.Helper()
		var inv accounts.Invitation
		json.Unmarshal([]byte(expect(send("POST", "invitations", cookie, map[string]string{"email": email, "role": role}), 201, "").body), &inv)
		return inv
	}
	token := func(link string) string { return strings.TrimPrefix(link, app.URL+"/?invite=") }
	scalar := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	alice := login("alice@example.test")
	// Until Alice accepts the published policies the API answers only her
	// account, the acceptance and deletion (terms 3(2), privacy policy 11).
	pending := func(cookie string) bool {
		t.Helper()
		var id struct{ PoliciesPending bool }
		json.Unmarshal([]byte(expect(send("GET", "auth/me", cookie, nil), 200, "").body), &id)
		return id.PoliciesPending
	}
	if !pending(alice) {
		t.Fatal("an account that accepted no policies is not asked to accept them")
	}
	for _, path := range []string{"system/health", "workspace/usage", "invitations", "workflows"} {
		expect(send("GET", path, alice, nil), 403, "policies_acceptance_required")
	}
	expect(send("POST", "invitations", alice, map[string]string{"email": "x@example.test", "role": "Editor"}), 403, "policies_acceptance_required")
	if body := expect(send("GET", "account", alice, nil), 200, "alice@example.test").body; strings.Contains(body, "termsVersion") || strings.Contains(body, "policiesAcceptedAt") {
		t.Fatalf("an account that accepted nothing reports accepted policies: %s", body)
	}
	expect(send("POST", "account/policies", alice, map[string]string{"termsVersion": "2026-10", "privacyVersion": "2026-11"}), 422, "terms_required")
	expect(send("POST", "account/policies", alice, map[string]string{"termsVersion": "2026-11"}), 422, "terms_required")
	expect(send("POST", "account/policies", alice, map[string]string{"termsVersion": "2026-11", "privacyVersion": "2026-11"}), 204, "")
	if pending(alice) || scalar(`SELECT count(*) FROM audit_logs WHERE action = 'account.policies_accepted'`) != 1 ||
		scalar(`SELECT count(*) FROM users WHERE email = 'alice@example.test' AND terms_version = '2026-11' AND accepted_at IS NOT NULL`) != 1 {
		t.Fatal("acceptance not recorded")
	}
	expect(send("GET", "system/health", alice, nil), 200, "checks")

	// Publishing a new terms version asks again on the next request, on any
	// server process of the instance (sessions live in the database).
	revised := *cfg
	revised.TermsVersion = "2026-12"
	next := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), polling.NewManager(p, nil, inserter),
		server.WithAccounts(accounts.New(&revised, p, store, mail, nil))))
	defer next.Close()
	onNext := func(method, path string, body string) (int, string) {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, next.URL+"/api/v1/"+path, reader)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: alice})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	if code, body := onNext("GET", "auth/me", ""); code != 200 || !strings.Contains(body, `"policiesPending":true`) {
		t.Fatalf("changed terms not pending: %d %s", code, body)
	}
	if code, body := onNext("GET", "workflows", ""); code != 403 || !strings.Contains(body, "policies_acceptance_required") {
		t.Fatalf("changed terms not enforced: %d %s", code, body)
	}
	if code, _ := onNext("POST", "account/policies", `{"termsVersion":"2026-11","privacyVersion":"2026-11"}`); code != 422 {
		t.Fatalf("old terms accepted again: %d", code)
	}
	if code, _ := onNext("POST", "account/policies", `{"termsVersion":"2026-12","privacyVersion":"2026-11"}`); code != 204 {
		t.Fatalf("new terms not accepted: %d", code)
	}
	if _, body := onNext("GET", "account", ""); !strings.Contains(body, `"termsVersion":"2026-12"`) || !strings.Contains(body, `"privacyVersion":"2026-11"`) {
		t.Fatalf("account does not show the accepted versions: %s", body)
	}
	if code, _ := onNext("GET", "workflows", ""); code != 200 {
		t.Fatalf("accepted account still refused: %d", code)
	}
	// Back on the original server, published version 2026-11 differs from the
	// accepted 2026-12, so it asks again; accept 2026-11 to continue the test.
	expect(send("POST", "account/policies", alice, map[string]string{"termsVersion": "2026-11", "privacyVersion": "2026-11"}), 204, "")

	team := me(alice).WorkspaceID
	expect(send("POST", "invitations", alice, map[string]string{"email": "not an address", "role": "Editor"}), 422, "invalid_invitation")
	expect(send("POST", "invitations", alice, map[string]string{"email": "x@example.test", "role": "Owner"}), 422, "invalid_invitation")
	expect(send("POST", "invitations", alice, map[string]string{"email": "Alice@example.test", "role": "Editor"}), 409, "already_member")

	// A new user signs up with the invited address and joins the workspace instead of getting one.
	bobInvite := invite(alice, "Bob@Example.test", "Editor")
	if bobInvite.Email != "bob@example.test" || !bobInvite.Emailed || !strings.HasPrefix(bobInvite.Link, app.URL+"/?invite=") {
		t.Fatalf("invitation %+v", bobInvite)
	}
	if mail.last(t, "bob@example.test") != bobInvite.Link {
		t.Fatal("the emailed link differs from the returned link")
	}
	var info accounts.InvitationInfo
	json.Unmarshal([]byte(expect(send("POST", "invitations/lookup", "", map[string]string{"token": token(bobInvite.Link)}), 200, "").body), &info)
	if info.Workspace != "Team" || info.Role != "Editor" || info.Email != "bob@example.test" {
		t.Fatalf("lookup %+v", info)
	}
	expect(send("POST", "invitations/lookup", "", map[string]string{"token": "unknown"}), 410, "link_invalid")
	var listed struct{ Items []accounts.Invitation }
	json.Unmarshal([]byte(expect(send("GET", "invitations", alice, nil), 200, "").body), &listed)
	if len(listed.Items) != 1 || listed.Items[0].Link != "" {
		t.Fatalf("invitation list must not repeat links: %+v", listed.Items)
	}
	workspaces := scalar(`SELECT count(*) FROM workspaces`)
	expect(send("POST", "auth/signup", "", map[string]string{"name": "Bob", "email": "bob@example.test", "password": password, "termsVersion": "2026-11", "privacyVersion": "2026-11"}), 202, "")
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(mail.last(t, "bob@example.test"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var bob string
	for _, c := range res.Cookies() {
		if c.Name == "brightflow_session" {
			bob = c.Value
		}
	}
	if id := me(bob); id.WorkspaceID != team || id.Role != "Editor" || scalar(`SELECT count(*) FROM workspaces`) != workspaces {
		t.Fatalf("invited sign-up joined %+v", id)
	}
	expect(send("POST", "invitations/lookup", "", map[string]string{"token": token(bobInvite.Link)}), 410, "link_invalid")
	// Editors cannot invite or change roles.
	expect(send("POST", "invitations", bob, map[string]string{"email": "x@example.test", "role": "Viewer"}), 403, "permission_denied")

	// An existing account accepts; another account cannot use the link.
	first := invite(alice, "carol@example.test", "Operator")
	carolInvite := invite(alice, "carol@example.test", "Viewer") // replaces the first
	expect(send("POST", "invitations/lookup", "", map[string]string{"token": token(first.Link)}), 410, "link_invalid")
	carol, dave := login("carol@example.test"), login("dave@example.test")
	own := me(carol).WorkspaceID
	expect(send("POST", "invitations/accept", dave, map[string]string{"token": token(carolInvite.Link)}), 403, "invitation_email_mismatch")
	accepted := expect(send("POST", "invitations/accept", carol, map[string]string{"token": token(carolInvite.Link)}), 204, "")
	expect(send("GET", "auth/me", carol, nil), 401, "") // the old session ended
	carol = accepted.cookie
	if id := me(carol); id.WorkspaceID != team || id.Role != "Viewer" {
		t.Fatalf("accepted %+v", id)
	}
	var mine struct {
		Items   []accounts.Workspace
		Current string
	}
	json.Unmarshal([]byte(expect(send("GET", "account/workspaces", carol, nil), 200, "").body), &mine)
	if len(mine.Items) != 2 || mine.Current != team {
		t.Fatalf("workspaces %+v", mine)
	}
	expect(send("POST", "auth/workspace", carol, map[string]string{"workspaceId": me(dave).WorkspaceID}), 404, "not_a_member")
	switched := expect(send("POST", "auth/workspace", carol, map[string]string{"workspaceId": own}), 204, "")
	expect(send("GET", "auth/me", carol, nil), 401, "")
	if id := me(switched.cookie); id.WorkspaceID != own || id.Role != "Administrator" {
		t.Fatalf("switched %+v", id)
	}
	carol = expect(send("POST", "auth/workspace", switched.cookie, map[string]string{"workspaceId": team}), 204, "").cookie

	// Google sign-up with an invited address joins too.
	invite(alice, "erin@example.test", "Viewer")
	google.set(map[string]any{"sub": "g-erin", "email": "erin@example.test", "email_verified": true, "name": "Erin"})
	jar, _ := cookiejar.New(nil)
	res, err = (&http.Client{Jar: jar}).Get(app.URL + "/api/auth/google/start?accept=1")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	appURL, _ := url.Parse(app.URL)
	var erin string
	for _, c := range jar.Cookies(appURL) {
		if c.Name == "brightflow_session" {
			erin = c.Value
		}
	}
	if id := me(erin); id.WorkspaceID != team || id.Role != "Viewer" {
		t.Fatalf("Google invitee %+v", id)
	}

	// Revoked invitations stop working.
	frank := invite(alice, "frank@example.test", "Editor")
	expect(send("DELETE", "invitations/"+frank.ID, alice, nil), 204, "")
	expect(send("DELETE", "invitations/"+frank.ID, alice, nil), 404, "invitation_not_found")
	expect(send("POST", "invitations/lookup", "", map[string]string{"token": token(frank.Link)}), 410, "link_invalid")

	// Roles: the last Administrator cannot be demoted or removed.
	var members struct{ Items []accounts.Member }
	json.Unmarshal([]byte(expect(send("GET", "members", bob, nil), 200, "").body), &members)
	if len(members.Items) != 4 {
		t.Fatalf("members %+v", members.Items)
	}
	id := func(email string) string {
		for _, m := range members.Items {
			if m.Email == email {
				return m.ID
			}
		}
		t.Fatalf("no member %s", email)
		return ""
	}
	aliceID, bobID, carolID, erinID := id("alice@example.test"), id("bob@example.test"), id("carol@example.test"), id("erin@example.test")
	expect(send("PUT", "members/"+aliceID, alice, map[string]string{"role": "Editor"}), 409, "last_administrator")
	expect(send("DELETE", "members/"+aliceID, alice, nil), 409, "last_administrator")
	expect(send("PUT", "members/"+bobID, bob, map[string]string{"role": "Administrator"}), 403, "permission_denied")
	expect(send("DELETE", "members/"+carolID, bob, nil), 403, "permission_denied")
	expect(send("PUT", "members/"+bobID, alice, map[string]string{"role": "Administrator"}), 204, "")
	if me(bob).Role != "Administrator" {
		t.Fatal("role change must apply to the existing session")
	}
	// Bob's work stays in the team after he leaves; see the account deletion at the end.
	expect(send("POST", "workflows", bob, map[string]any{"name": "Bob's flow", "definition": json.RawMessage(
		`{"schemaVersion":1,"nodes":[{"id":"tick","type":"core.schedule","config":{"cron":"*/5 * * * *"}}],"edges":[]}`)}), 201, "")
	expect(send("PUT", "members/"+aliceID, alice, map[string]string{"role": "Editor"}), 204, "")
	expect(send("PUT", "members/00000000-0000-0000-0000-000000000000", bob, map[string]string{"role": "Viewer"}), 404, "member_not_found")

	// Removal ends the member's sessions in the workspace; carol keeps her own workspace.
	expect(send("DELETE", "members/"+carolID, bob, nil), 204, "")
	expect(send("GET", "auth/me", carol, nil), 401, "")
	if id := me(login("carol@example.test")); id.WorkspaceID != own {
		t.Fatalf("removed member signs in to %+v", id)
	}
	// Leaving: an account without another workspace gets a new one at its next sign-in.
	expect(send("DELETE", "members/"+erinID, erin, nil), 204, "")
	expect(send("GET", "auth/me", erin, nil), 401, "")
	expect(send("DELETE", "members/"+bobID, bob, nil), 409, "last_administrator")
	expect(send("PUT", "members/"+aliceID, bob, map[string]string{"role": "Administrator"}), 204, "")
	expect(send("DELETE", "members/"+bobID, bob, nil), 204, "")
	if id := me(login("bob@example.test")); id.WorkspaceID == team || id.Role != "Administrator" {
		t.Fatalf("bob after leaving %+v", id)
	}
	if scalar(`SELECT count(*) FROM audit_logs WHERE workspace_id = $1 AND action LIKE 'member.%'`, team) < 8 {
		t.Fatal("member changes are not audited")
	}
	// Carol, who left a shared workspace, can still delete her account.
	carol = login("carol@example.test")
	expect(send("POST", "account/delete", carol, map[string]string{"password": password}), 204, "")

	// Bob published a workflow in the team he left: the account is anonymised,
	// not deleted, and the workflow keeps its history.
	bob = login("bob@example.test")
	expect(send("POST", "account/delete", bob, map[string]string{"password": password}), 204, "")
	expect(send("GET", "auth/me", bob, nil), 401, "")
	if scalar(`SELECT count(*) FROM users WHERE email LIKE '%bob%'`) != 0 ||
		scalar(`SELECT count(*) FROM users WHERE id = $1 AND deleted_at IS NOT NULL AND password_hash IS NULL AND name = ''
			AND email = 'deleted-' || id || '@deleted.invalid'`, bobID) != 1 ||
		scalar(`SELECT count(*) FROM user_identities WHERE user_id = $1`, bobID)+scalar(`SELECT count(*) FROM workspace_members WHERE user_id = $1`, bobID) != 0 ||
		scalar(`SELECT count(*) FROM workflow_versions v JOIN workflows w ON w.id = v.workflow_id WHERE w.workspace_id = $1 AND v.published_by = $2`, team, bobID) != 1 {
		t.Fatal("account with shared history is not anonymised")
	}
	// The address is free again.
	expect(send("POST", "invitations", alice, map[string]string{"email": "bob@example.test", "role": "Viewer"}), 201, "")
}
