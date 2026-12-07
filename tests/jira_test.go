package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestJiraIntegration(t *testing.T) {
	p, _ := cluster(t)
	ctx := context.Background()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	var rawKey [32]byte
	rand.Read(rawKey[:])
	key, err := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	if err != nil {
		t.Fatal(err)
	}
	token := "mock-" + rand.Text()
	var metadataRequests, writes atomic.Int32
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data map[string]json.RawMessage
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&data)
		}
		w.Header().Set("Content-Type", "application/json")
		expectedBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("jira@example.test:"+token))
		if r.Header.Get("Authorization") != expectedBasic && r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/rest/api/3") {
		case "GET /myself":
			json.NewEncoder(w).Encode(map[string]string{"accountId": "mock-user", "displayName": "Jira User", "extra": token})
		case "GET /project/search":
			metadataRequests.Add(1)
			io.WriteString(w, `{"values":[{"id":"10000","key":"DEV"}]}`)
		case "GET /issue/DEV-1":
			json.NewEncoder(w).Encode(map[string]any{"key": "DEV-1", "fields": map[string]string{"summary": "Example", "mockSecret": token}})
		case "POST /search/jql":
			if string(data["jql"]) == `"rate limit"` {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(429)
				return
			}
			if string(data["jql"]) != `"project = DEV"` {
				t.Error("unexpected JQL body")
			}
			io.WriteString(w, `{"issues":[{"key":"DEV-1"}],"nextPageToken":"page-two"}`)
		case "POST /issue":
			writes.Add(1)
			w.WriteHeader(201)
			io.WriteString(w, `{"key":"DEV-2"}`)
		case "PUT /issue/DEV-1":
			writes.Add(1)
			if !bytes.Contains(data["fields"], []byte("customfield_10022")) {
				t.Error("missing custom field")
			}
			w.WriteHeader(204)
		case "GET /issue/DEV-1/transitions":
			if r.URL.Query().Get("expand") != "transitions.fields" {
				t.Error("missing transition field expansion")
			}
			io.WriteString(w, `{"transitions":[{"id":"11","to":{"id":"10001","name":"Done"},"fields":{"resolution":{"required":true}}},{"id":"12","to":{"id":"10001","name":"Done"}}]}`)
		case "POST /issue/DEV-1/transitions":
			writes.Add(1)
			if string(data["transition"]) != `{"id":"11"}` || !bytes.Contains(data["fields"], []byte("resolution")) {
				t.Error("wrong transition or fields")
			}
			w.WriteHeader(204)
		case "POST /issue/DEV-1/comment", "PUT /issue/DEV-1/comment/10002":
			writes.Add(1)
			if !bytes.Contains(data["body"], []byte(`"type":"doc"`)) {
				t.Error("expected ADF")
			}
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			}
			io.WriteString(w, `{"id":"10002"}`)
		default:
			t.Errorf("unexpected Jira path %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	target, _ := url.Parse(mock.URL)
	client := jira.NewClient(transportFunc(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		switch req.URL.Host {
		case "demo.atlassian.net":
		case "api.atlassian.com":
			prefix := "/ex/jira/4af75a2c-00c3-4f2c-a627-2514fcb6cfa1"
			if !strings.HasPrefix(path, prefix+"/") {
				t.Error("incorrect scoped token URL")
			}
			path = strings.TrimPrefix(path, prefix)
		default:
			t.Error("invalid mock Jira host")
		}
		copy := req.Clone(req.Context())
		copy.URL.Host = target.Host
		copy.URL.Path = path
		return mock.Client().Transport.RoundTrip(copy)
	}))
	store := auth.NewStore(p)
	password := rand.Text()
	if err := store.CreateAccount(ctx, "admin@example.test", password, "Engineering", "UTC"); err != nil {
		t.Fatal(err)
	}
	session, err := store.Login(ctx, "admin@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	connections := connection.New(p, key, client)
	connections.Atlassian = &connection.AtlassianApp{ClientID: cloudClientID, ClientSecret: cloudClientSecret}
	srv := httptest.NewServer(server.New(store, web.Assets(), false, connections, nil, nil))
	defer srv.Close()
	base := "/api/v1/connections"
	request := func(method, path string, body any, cookie string, want int) ([]byte, http.Header) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: cookie})
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		payload, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want || bytes.Contains(payload, []byte(token)) {
			t.Fatalf("%s %s: status %d want %d; safe body %s", method, path, resp.StatusCode, want, strings.ReplaceAll(string(payload), token, "[redacted]"))
		}
		return payload, resp.Header
	}
	request("GET", base, nil, "", 401)
	input := connection.Input{Name: "Main Jira", Config: jira.Config{AuthType: jira.APIToken, Site: "https://demo.atlassian.net", Email: "jira@example.test"}, Token: token}
	body, _ := request("POST", base, input, session, 201)
	var saved connection.Connection
	if err := json.Unmarshal(body, &saved); err != nil || saved.ID == "" {
		t.Fatalf("invalid saved connection: %v", err)
	}
	connectionPath := base + "/" + saved.ID
	var ciphertext []byte
	if err := p.QueryRow(ctx, "SELECT ciphertext FROM credentials WHERE connection_id=$1", saved.ID).Scan(&ciphertext); err != nil || len(ciphertext) == 0 || bytes.Contains(ciphertext, []byte(token)) {
		t.Fatal("credential was not encrypted")
	}
	request("POST", connectionPath+"/test", nil, session, 200)
	request("GET", connectionPath+"/metadata/projects", nil, session, 200)
	request("GET", connectionPath+"/metadata/projects", nil, session, 200)
	request("POST", connectionPath+"/refresh", nil, session, 200)
	if metadataRequests.Load() != 2 {
		t.Fatal("metadata cache or refresh failed")
	}
	op := func(data map[string]any, status int) http.Header {
		_, header := request("POST", connectionPath+"/jira", data, session, status)
		return header
	}
	op(map[string]any{"action": "get", "issue": "DEV-1"}, 200)
	op(map[string]any{"action": "search", "jql": "project = DEV"}, 200)
	if header := op(map[string]any{"action": "search", "jql": "rate limit"}, 429); header.Get("Retry-After") != "2" {
		t.Fatal("Retry-After was lost")
	}
	op(map[string]any{"action": "create", "fields": map[string]any{"project": map[string]string{"key": "DEV"}, "summary": "New issue", "issuetype": map[string]string{"id": "10000"}}}, 200)
	op(map[string]any{"action": "update", "issue": "DEV-1", "fields": map[string]any{"customfield_10022": "updated"}}, 200)
	op(map[string]any{"action": "update", "issue": "DEV-1", "fields": map[string]any{"status": "Done"}}, 422)
	op(map[string]any{"action": "transition", "issue": "DEV-1", "targetStatus": "10001"}, 422)
	op(map[string]any{"action": "transition", "issue": "DEV-1", "targetStatus": "10001", "transitionId": "11"}, 422)
	op(map[string]any{"action": "transition", "issue": "DEV-1", "targetStatus": "10001", "transitionId": "11", "fields": map[string]any{"resolution": map[string]string{"id": "1"}}}, 200)
	op(map[string]any{"action": "comment", "issue": "DEV-1", "text": "First paragraph\nSecond paragraph"}, 200)
	op(map[string]any{"action": "update-comment", "issue": "DEV-1", "commentId": "10002", "text": "Updated comment"}, 200)
	if writes.Load() != 5 {
		t.Fatal("unexpected Jira writes")
	}
	input.Revision = saved.Revision
	input.Token = ""
	input.Site = "https://other.atlassian.net"
	request("PUT", connectionPath, input, session, 422)
	input.Site = saved.Site
	input.Name = "Updated Jira"
	request("PUT", connectionPath, input, session, 200)
	request("PUT", connectionPath, input, session, 409)
	for _, authType := range []string{jira.ScopedToken, jira.ServiceAccount} {
		input = connection.Input{Name: authType, Config: jira.Config{AuthType: authType, CloudID: "4af75a2c-00c3-4f2c-a627-2514fcb6cfa1"}, Token: token}
		if authType == jira.ScopedToken {
			input.Email = "jira@example.test"
		}
		body, _ := request("POST", base, input, session, 201)
		var created connection.Connection
		if err := json.Unmarshal(body, &created); err != nil {
			t.Fatal(err)
		}
		request("POST", base+"/"+created.ID+"/test", nil, session, 200)
	}
	if _, err := p.Exec(ctx, `WITH u AS (INSERT INTO users(email,password_hash,email_verified_at) VALUES('other@example.test',$1,now()) RETURNING id),
	     w AS(INSERT INTO workspaces(name,timezone) VALUES('Other','UTC') RETURNING id)
	     INSERT INTO workspace_members(workspace_id,user_id,role) SELECT w.id,u.id,'Administrator' FROM w,u`, auth.Hash(password)); err != nil {
		t.Fatal(err)
	}
	other, err := store.Login(ctx, "other@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	request("GET", connectionPath, nil, other, 404)
	request("POST", connectionPath+"/test", nil, other, 404)
	request("DELETE", connectionPath+"?revision=2", nil, other, 404)
	request("DELETE", connectionPath+"?revision=1", nil, session, 409)
	request("DELETE", connectionPath+"?revision=2", nil, session, 204)
	request("GET", connectionPath, nil, session, 404)
	if *browser {
		browserCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(browserCtx, "npm", "run", "test:e2e", "--", "connections.spec.ts")
		cmd.Dir = "../web"
		cmd.Env = append(os.Environ(), "BRIGHTFLOW_TEST_URL="+srv.URL, "BRIGHTFLOW_TEST_ADMIN_PASSWORD="+password, "BRIGHTFLOW_TEST_MOCK_TOKEN="+token)
		if *browserChannel != "" {
			cmd.Env = append(cmd.Env, "BRIGHTFLOW_BROWSER_CHANNEL="+*browserChannel)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("connection browser test: %v\n%s", err, out)
		}
		t.Log(string(out))
	}
}
