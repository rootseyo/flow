package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// The registry is built on first use; connector node types must be registered before any test validates a workflow.
func init() { integrations.Register() }

const (
	mockCloud    = "4af75a2c-00c3-4f2c-a627-2514fcb6cfa1"
	mockClientID = "bf-client-id-0001"
	mockSecret   = "good-secret-0001"
	jiraFormat   = "2006-01-02T15:04:05.000-0700"
)

type mockIssue struct {
	ID, Key, Summary, Status, Priority string
	Created, Updated                   time.Time
	Hidden                             bool // Not yet visible in the search index.
	Labels                             []string
	Comments                           []mockComment
}

type mockComment struct{ ID, Text, Key string }

// mockJira models the Atlassian token endpoint and the Jira search API.
type mockJira struct {
	t           *testing.T
	mu          sync.Mutex
	zone        *time.Location
	issues      []*mockIssue
	tokens      map[string]bool
	tokenCalls  atomic.Int32
	searchCalls atomic.Int32
	failPage    int // 1-based page that returns 500 on the next search
	rateLimit   bool
	limitReason string // RateLimit-Reason of the 429
	nearLimit   bool   // send X-RateLimit-NearLimit: true
	forbidden   bool
	// Write failure injection, consumed once each.
	commentFailAfterApply int // apply the comment, then answer 500
	transitionFailBefore  int // answer 503 without applying
	updateRateLimited     int // answer 429 with Retry-After 1
	writes                atomic.Int32
}

var windowPattern = regexp.MustCompile(`^\(project = DEV\) AND updated >= "([^"]+)" AND updated <= "([^"]+)" ORDER BY updated ASC, key ASC$`)

func (m *mockJira) add(key, status, priority string, created, updated time.Time) *mockIssue {
	m.mu.Lock()
	defer m.mu.Unlock()
	issue := &mockIssue{ID: strconv.Itoa(10000 + len(m.issues)), Key: key, Summary: "Issue " + key, Status: status, Priority: priority, Created: created, Updated: updated}
	m.issues = append(m.issues, issue)
	return issue
}

func (m *mockJira) update(issue *mockIssue, change func(*mockIssue)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(issue)
}

func (m *mockJira) issueJSON(issue *mockIssue) map[string]any {
	return map[string]any{"id": issue.ID, "key": issue.Key, "self": "https://api.atlassian.com/x", "fields": map[string]any{
		"summary":  issue.Summary,
		"status":   map[string]any{"id": map[string]string{"To Do": "1", "In Progress": "3", "Done": "4"}[issue.Status], "name": issue.Status, "iconUrl": "https://example.test/" + rand.Text()},
		"priority": map[string]any{"id": issue.Priority, "name": "P" + issue.Priority},
		"labels":   append([]string{}, issue.Labels...),
		"created":  issue.Created.In(m.zone).Format(jiraFormat),
		"updated":  issue.Updated.In(m.zone).Format(jiraFormat),
		"description": map[string]any{"type": "doc", "version": 1, "content": []any{
			map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Body of " + issue.Key}}},
		}},
	}}
}

func (m *mockJira) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/oauth/token" {
		m.tokenCalls.Add(1)
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.ParseForm() != nil ||
			r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("client_id") != mockClientID {
			w.WriteHeader(400)
			return
		}
		if r.PostForm.Get("client_secret") != mockSecret {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":"access_denied"}`)
			return
		}
		token := "access-" + rand.Text()
		m.mu.Lock()
		m.tokens[token] = true
		m.mu.Unlock()
		// Slow enough that concurrent requests would overlap without the lock.
		time.Sleep(50 * time.Millisecond)
		json.NewEncoder(w).Encode(map[string]any{"access_token": token, "token_type": "Bearer", "expires_in": 3600, "scope": "read:jira-work"})
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	m.mu.Lock()
	valid, forbidden, limited, reason, near := m.tokens[token], m.forbidden, m.rateLimit, m.limitReason, m.nearLimit
	m.mu.Unlock()
	if near {
		w.Header().Set("X-RateLimit-NearLimit", "true")
	}
	if !valid {
		w.WriteHeader(401)
		return
	}
	if forbidden {
		w.WriteHeader(403)
		return
	}
	if limited {
		w.Header().Set("Retry-After", "2")
		if reason != "" {
			w.Header().Set("RateLimit-Reason", reason)
		}
		w.WriteHeader(429)
		return
	}
	var body map[string]json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/ex/jira/"+mockCloud+"/rest/api/3") {
	case "GET /myself":
		io.WriteString(w, `{"accountId":"svc-1","displayName":"BrightFlow service","timeZone":"Asia/Seoul"}`)
	case "POST /search/approximate-count":
		io.WriteString(w, `{"count":7}`)
	case "POST /search/jql":
		m.search(w, body)
	default:
		if m.issueAPI(w, r, body) {
			return
		}
		m.t.Errorf("unexpected Jira request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
	}
}

var issuePath = regexp.MustCompile(`^/ex/jira/` + mockCloud + `/rest/api/3/issue/([A-Z]+-[0-9]+)(/transitions|/comment)?$`)

var transitionsFrom = map[string][]struct{ ID, To, ToID string }{
	"To Do":       {{"21", "In Progress", "3"}, {"41", "Done", "4"}},
	"In Progress": {{"31", "Done", "4"}},
}

// issueAPI serves single-issue reads and writes. Every write changes "updated".
func (m *mockJira) issueAPI(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) bool {
	match := issuePath.FindStringSubmatch(r.URL.Path)
	if match == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var issue *mockIssue
	for _, candidate := range m.issues {
		if candidate.Key == match[1] {
			issue = candidate
		}
	}
	if issue == nil {
		w.WriteHeader(404)
		return true
	}
	touch := func() { issue.Updated = time.Now().Truncate(time.Millisecond) }
	switch r.Method + " " + match[2] {
	case "GET ":
		json.NewEncoder(w).Encode(m.issueJSON(issue))
	case "PUT ":
		if m.updateRateLimited > 0 {
			m.updateRateLimited--
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			return true
		}
		var fields struct {
			Labels []string `json:"labels"`
		}
		json.Unmarshal(body["fields"], &fields)
		issue.Labels = fields.Labels
		m.writes.Add(1)
		touch()
		w.WriteHeader(204)
	case "GET /transitions":
		var list []map[string]any
		for _, t := range transitionsFrom[issue.Status] {
			list = append(list, map[string]any{"id": t.ID, "to": map[string]string{"id": t.ToID, "name": t.To}})
		}
		json.NewEncoder(w).Encode(map[string]any{"transitions": list})
	case "POST /transitions":
		if m.transitionFailBefore > 0 {
			m.transitionFailBefore--
			w.WriteHeader(503)
			return true
		}
		var transition struct{ ID string }
		json.Unmarshal(body["transition"], &transition)
		for _, t := range transitionsFrom[issue.Status] {
			if t.ID == transition.ID {
				issue.Status = t.To
				m.writes.Add(1)
				touch()
				w.WriteHeader(204)
				return true
			}
		}
		w.WriteHeader(400)
	case "POST /comment":
		var properties []struct {
			Key   string
			Value struct{ IdempotencyKey string }
		}
		json.Unmarshal(body["properties"], &properties)
		key := ""
		for _, p := range properties {
			if p.Key == jira.IdempotencyProperty {
				key = p.Value.IdempotencyKey
			}
		}
		comment := mockComment{ID: strconv.Itoa(20000 + len(issue.Comments)), Text: string(body["body"]), Key: key}
		issue.Comments = append(issue.Comments, comment)
		m.writes.Add(1)
		touch()
		if m.commentFailAfterApply > 0 {
			m.commentFailAfterApply--
			w.WriteHeader(500)
			return true
		}
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]string{"id": comment.ID})
	case "GET /comment":
		if r.URL.Query().Get("expand") != "properties" {
			m.t.Error("comments must be read with properties")
		}
		var list []any
		for _, c := range issue.Comments {
			list = append(list, map[string]any{"id": c.ID, "properties": []any{map[string]any{"key": jira.IdempotencyProperty, "value": map[string]string{"idempotencyKey": c.Key}}}})
		}
		json.NewEncoder(w).Encode(map[string]any{"comments": list})
	default:
		w.WriteHeader(405)
	}
	return true
}

func (m *mockJira) search(w http.ResponseWriter, body map[string]json.RawMessage) {
	m.searchCalls.Add(1)
	var jql, tokenValue string
	var size int
	json.Unmarshal(body["jql"], &jql)
	json.Unmarshal(body["nextPageToken"], &tokenValue)
	json.Unmarshal(body["maxResults"], &size)
	if strings.HasSuffix(jql, "ORDER BY updated DESC") {
		io.WriteString(w, `{"issues":[]}`)
		return
	}
	match := windowPattern.FindStringSubmatch(jql)
	if match == nil {
		m.t.Errorf("unexpected JQL %q", jql)
		w.WriteHeader(400)
		return
	}
	// JQL minute literals are interpreted in the account's time zone.
	from, err1 := time.ParseInLocation("2006/01/02 15:04", match[1], m.zone)
	to, err2 := time.ParseInLocation("2006/01/02 15:04", match[2], m.zone)
	if err1 != nil || err2 != nil {
		m.t.Errorf("invalid JQL dates %q", jql)
	}
	offset, _ := strconv.Atoi(tokenValue)
	m.mu.Lock()
	defer m.mu.Unlock()
	page := offset/size + 1
	if m.failPage == page {
		m.failPage = 0
		w.WriteHeader(500)
		return
	}
	var visible []*mockIssue
	for _, issue := range m.issues {
		if !issue.Hidden && !issue.Updated.Before(from) && !issue.Updated.After(to.Add(59*time.Second)) {
			visible = append(visible, issue)
		}
	}
	slices.SortStableFunc(visible, func(a, b *mockIssue) int {
		if c := a.Updated.Compare(b.Updated); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	end := min(offset+size, len(visible))
	result := map[string]any{"issues": []any{}, "isLast": end >= len(visible)}
	items := []any{}
	for _, issue := range visible[min(offset, len(visible)):end] {
		items = append(items, m.issueJSON(issue))
	}
	result["issues"] = items
	if end < len(visible) {
		result["nextPageToken"] = strconv.Itoa(end)
	}
	json.NewEncoder(w).Encode(result)
}

func TestPollingEngine(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	zone, _ := time.LoadLocation("Asia/Seoul")
	mock := &mockJira{t: t, zone: zone, tokens: map[string]bool{}}
	upstream := httptest.NewTLSServer(mock)
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	client := jira.NewClient(transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.atlassian.com" && req.URL.Host != "auth.atlassian.com" {
			t.Errorf("request to unexpected host %s", req.URL.Host)
		}
		copy := req.Clone(req.Context())
		copy.URL.Host = target.Host
		return upstream.Client().Transport.RoundTrip(copy)
	}))
	var rawKey [32]byte
	rand.Read(rawKey[:])
	key, err := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	if err != nil {
		t.Fatal(err)
	}
	connections := connection.New(p, key, client)
	integrations.Configure(p, connections)
	defer integrations.Configure(nil, nil)
	opts := polling.DefaultOptions()
	opts.PageSize, opts.MinInterval = 2, 30*time.Second
	engine := polling.New(p, connections, opts)
	inserter, err := queue.Inserter(p)
	if err != nil {
		t.Fatal(err)
	}
	manager := polling.NewManager(p, engine, inserter)
	store := auth.NewStore(p)
	password := rand.Text()
	if err := store.CreateAccount(ctx, "admin@example.test", password, "Engineering", "UTC"); err != nil {
		t.Fatal(err)
	}
	session, err := store.Login(ctx, "admin@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(store, web.Assets(), false, connections, workflow.New(p, inserter), manager))
	defer srv.Close()
	call := func(method, path string, body any, want int, out any) string {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			reader = bytes.NewReader(data)
		}
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, reader)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: session})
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
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(string(data), mockSecret) {
			t.Fatalf("%s %s leaked the client secret", method, path)
		}
		return string(data)
	}
	scalar := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// --- Authentication -------------------------------------------------
	var conn connection.Connection
	call("POST", "/api/v1/connections", map[string]any{"name": "Jira OAuth", "authType": "oauth_client_credentials", "cloudId": mockCloud,
		"clientId": mockClientID, "clientSecret": "wrong-secret-01"}, 201, &conn)
	if conn.Status != "CONFIGURATION_REQUIRED" || conn.Support != "pending_verification" || conn.EventMode != "polling" {
		t.Fatalf("unexpected new connection %+v", conn)
	}
	call("POST", "/api/v1/connections", map[string]any{"name": "Webhook", "authType": "oauth_client_credentials", "cloudId": mockCloud,
		"clientId": mockClientID, "clientSecret": mockSecret, "eventMode": "webhook"}, 422, nil)
	call("POST", "/api/v1/connections/"+conn.ID+"/test", nil, 422, nil) // invalid client secret
	call("GET", "/api/v1/connections/"+conn.ID, nil, 200, &conn)
	if conn.Status != "AUTHENTICATION_FAILED" {
		t.Fatalf("invalid secret should mark the connection, got %s", conn.Status)
	}
	call("PUT", "/api/v1/connections/"+conn.ID, map[string]any{"name": "Jira OAuth", "authType": "oauth_client_credentials", "cloudId": mockCloud,
		"clientId": mockClientID, "clientSecret": mockSecret, "revision": conn.Revision}, 200, &conn)
	var identity struct{ AccountID, TimeZone string }
	call("POST", "/api/v1/connections/"+conn.ID+"/test", nil, 200, &identity)
	call("GET", "/api/v1/connections/"+conn.ID, nil, 200, &conn)
	if identity.TimeZone != "Asia/Seoul" || conn.Status != "CONNECTED" || conn.AccountTimeZone != "Asia/Seoul" || conn.LastTestedAt == nil {
		t.Fatalf("authentication did not recover: %+v %+v", identity, conn)
	}
	stored := scalar(`SELECT count(*) FROM oauth_tokens WHERE connection_id = $1 AND ciphertext IS NOT NULL AND position($2::bytea in ciphertext) = 0`, conn.ID, []byte("access-"))
	if stored != 1 {
		t.Fatal("access token must be stored encrypted")
	}

	// Concurrent requests from two "processes" with cold caches share one token request.
	if _, err := p.Exec(ctx, `UPDATE oauth_tokens SET ciphertext = NULL, expires_at = 'epoch'`); err != nil {
		t.Fatal(err)
	}
	var workspace string
	if err := p.QueryRow(ctx, `SELECT workspace_id FROM connections WHERE id = $1`, conn.ID).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	before := mock.tokenCalls.Load()
	var wg sync.WaitGroup
	for _, service := range []*connection.Service{connection.New(p, key, client), connection.New(p, key, client)} {
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := service.Test(ctx, connection.Ref{ID: conn.ID, Workspace: workspace}); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	if got := mock.tokenCalls.Load() - before; got != 1 {
		t.Fatalf("concurrent requests made %d token requests, want 1", got)
	}
	// An expired or revoked access token is replaced once and the read is retried.
	mock.mu.Lock()
	clear(mock.tokens)
	mock.mu.Unlock()
	before = mock.tokenCalls.Load()
	call("POST", "/api/v1/connections/"+conn.ID+"/test", nil, 200, nil)
	if mock.tokenCalls.Load()-before != 1 {
		t.Fatal("a rejected token must be replaced")
	}
	// Revoked permission.
	mock.mu.Lock()
	mock.forbidden = true
	mock.mu.Unlock()
	call("POST", "/api/v1/connections/"+conn.ID+"/test", nil, 422, nil)
	call("GET", "/api/v1/connections/"+conn.ID, nil, 200, &conn)
	mock.mu.Lock()
	mock.forbidden = false
	mock.mu.Unlock()
	if conn.Status != "PERMISSION_DENIED" {
		t.Fatalf("expected PERMISSION_DENIED, got %s", conn.Status)
	}
	call("POST", "/api/v1/connections/"+conn.ID+"/test", nil, 200, nil)

	// --- Workflows with a Jira polling trigger --------------------------
	trigger := func(events, fields string) string {
		return fmt.Sprintf(`{"schemaVersion": 1, "nodes": [
		  {"id": "jira", "type": "jira.trigger", "config": {"connectionId": %q, "events": %s, "jql": "project = DEV", "fields": %s, "interval": 30}},
		  {"id": "summary", "type": "core.transform", "config": {"expression": "{'key': input.resourceKey, 'type': input.type, 'changed': input.changes.map(c, c.fieldId)}"}}
		], "edges": [{"from": "jira", "to": "summary"}]}`, conn.ID, events, fields)
	}
	var all, priority workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "All Jira changes", "definition": json.RawMessage(trigger(`["jira.issue.created","jira.issue.updated","jira.issue.transitioned"]`, `[]`))}, 201, &all)
	call("POST", "/api/v1/workflows", map[string]any{"name": "Priority changes", "definition": json.RawMessage(trigger(`["jira.issue.updated"]`, `["priority"]`))}, 201, &priority)
	call("POST", "/api/v1/workflows", map[string]any{"name": "Bad scope", "definition": json.RawMessage(strings.Replace(trigger(`["jira.issue.created"]`, `[]`), "project = DEV", "project = DEV ORDER BY key", 1))}, 422, nil)
	var manual workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "Manual", "definition": json.RawMessage(`{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}}],"edges":[]}`)}, 201, &manual)
	call("PUT", "/api/v1/workflows/"+manual.ID+"/activation", map[string]any{"version": 1}, 422, nil)
	var preview struct {
		ApproximateCount int `json:"approximateCount"`
	}
	call("POST", "/api/v1/trigger-preview", map[string]any{"connectionId": conn.ID, "jql": "project = DEV"}, 200, &preview)
	if preview.ApproximateCount != 7 {
		t.Fatalf("unexpected preview %+v", preview)
	}

	mock.add("DEV-1", "To Do", "3", time.Now().Add(-48*time.Hour), time.Now().Add(-47*time.Hour))
	call("PUT", "/api/v1/workflows/"+all.ID+"/activation", map[string]any{"version": 1}, 200, nil)
	call("PUT", "/api/v1/workflows/"+priority.ID+"/activation", map[string]any{"version": 1}, 200, nil)
	var streams struct {
		Items []struct {
			ID            string `json:"id"`
			Subscriptions int32  `json:"subscriptions"`
			Status        string `json:"status"`
		}
	}
	call("GET", "/api/v1/polling-streams", nil, 200, &streams)
	if len(streams.Items) != 1 || streams.Items[0].Subscriptions != 2 {
		t.Fatalf("workflows on the same connection and scope must share one stream: %+v", streams)
	}
	stream := streams.Items[0].ID
	poll := func() {
		t.Helper()
		if _, err := p.Exec(ctx, `UPDATE polling_streams SET next_poll_at = now()`); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.RunDue(ctx, inserter); err != nil {
			t.Fatal(err)
		}
	}
	events := func(where string, args ...any) int {
		t.Helper()
		return scalar(`SELECT count(*) FROM normalized_events WHERE `+where, args...)
	}
	executions := func(workflowID string) int {
		t.Helper()
		return scalar(`SELECT count(*) FROM workflow_executions WHERE workflow_id = $1 AND event_id IS NOT NULL`, workflowID)
	}

	// New issues, two with the same timestamp, across pages of two. Jira timestamps
	// have millisecond precision; keep them strictly after the activation instant.
	time.Sleep(1100 * time.Millisecond)
	now := time.Now().Truncate(time.Second)
	dev2 := mock.add("DEV-2", "To Do", "3", now, now)
	dev3 := mock.add("DEV-3", "To Do", "3", now, now)
	mock.add("DEV-4", "To Do", "3", now.Add(time.Second), now.Add(time.Second))
	poll()
	if n := events(`type = 'jira.issue.created'`); n != 3 {
		t.Fatalf("expected 3 created events, got %d", n)
	}
	if executions(all.ID) != 3 || executions(priority.ID) != 0 {
		t.Fatalf("unexpected routing: all=%d priority=%d", executions(all.ID), executions(priority.ID))
	}
	if events(`resource_key = 'DEV-1'`) != 0 || mock.searchCalls.Load() < 2 {
		t.Fatal("old issues must not be reported and results must be paginated")
	}

	// Overlapping windows return the same issues again without new events.
	poll()
	if events(`true`) != 3 || executions(all.ID) != 3 {
		t.Fatal("overlap window produced duplicates")
	}

	// Field changes: DEV-2's status changes twice between polls, DEV-3's priority once.
	later := time.Now().Truncate(time.Second).Add(time.Second)
	mock.update(dev2, func(i *mockIssue) { i.Status, i.Updated = "In Progress", later })
	mock.update(dev2, func(i *mockIssue) { i.Status, i.Updated = "Done", later.Add(time.Second) })
	mock.update(dev3, func(i *mockIssue) { i.Priority, i.Updated = "1", later })
	poll()
	var change struct{ From, To json.RawMessage }
	if err := p.QueryRow(ctx, `SELECT c->'from', c->'to' FROM normalized_events, json_array_elements(changes) c
		WHERE type = 'jira.issue.transitioned' AND resource_key = 'DEV-2' AND c->>'fieldId' = 'status'`).Scan(&change.From, &change.To); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(change.From), `"To Do"`) || !strings.Contains(string(change.To), `"Done"`) || strings.Contains(string(change.To), "iconUrl") {
		t.Fatalf("snapshot comparison must report the net change only: %s -> %s", change.From, change.To)
	}
	if events(`type = 'jira.issue.updated'`) != 2 || events(`type = 'jira.issue.transitioned'`) != 1 {
		rows, _ := p.Query(ctx, `SELECT resource_key, type, changes::text FROM normalized_events ORDER BY received_at`)
		for rows.Next() {
			var k, ty, ch string
			rows.Scan(&k, &ty, &ch)
			t.Log(k, ty, ch)
		}
		t.Fatal("unexpected change events")
	}
	if executions(all.ID) != 6 || executions(priority.ID) != 1 {
		t.Fatalf("field filter routing failed: all=%d priority=%d", executions(all.ID), executions(priority.ID))
	}

	// Search index delay: an issue that becomes visible after its window was read is still found.
	// It changed before the poll that missed it (after activation, so it is in scope).
	t0 := time.Now().Add(-300 * time.Millisecond)
	delayed := mock.add("DEV-5", "To Do", "3", t0, t0)
	delayed.Hidden = true
	poll()
	mock.update(delayed, func(i *mockIssue) { i.Hidden = false })
	poll()
	if events(`resource_key = 'DEV-5' AND type = 'jira.issue.created'`) != 1 {
		t.Fatal("index delay within the overlap window must be tolerated")
	}

	// A failed page leaves the checkpoint and stores nothing from the run.
	var checkpoint time.Time
	p.QueryRow(ctx, `SELECT checkpoint FROM polling_streams`).Scan(&checkpoint)
	t1 := time.Now().Truncate(time.Second)
	for _, k := range []string{"DEV-6", "DEV-7", "DEV-8"} {
		mock.add(k, "To Do", "3", t1, t1)
	}
	mock.mu.Lock()
	mock.failPage = 2
	mock.mu.Unlock()
	poll()
	var after time.Time
	var status, lastError string
	var failures int
	p.QueryRow(ctx, `SELECT checkpoint, status, last_error, consecutive_failures FROM polling_streams`).Scan(&after, &status, &lastError, &failures)
	if !after.Equal(checkpoint) || status != "failing" || failures != 1 || events(`resource_key IN ('DEV-6','DEV-7','DEV-8')`) != 0 {
		t.Fatalf("partial poll must not commit: %v %v %s %d", checkpoint, after, status, failures)
	}
	if scalar(`SELECT count(*) FROM polling_runs WHERE status = 'failed'`) != 1 {
		t.Fatal("failed run not recorded")
	}
	poll()
	if events(`resource_key IN ('DEV-6','DEV-7','DEV-8')`) != 3 || scalar(`SELECT consecutive_failures FROM polling_streams`) != 0 {
		t.Fatal("recovery after a failed page did not complete")
	}

	// HTTP 429 pauses the connection for at least Retry-After.
	mock.mu.Lock()
	mock.rateLimit = true
	mock.mu.Unlock()
	poll()
	call("GET", "/api/v1/connections/"+conn.ID, nil, 200, &conn)
	if conn.Status != "RATE_LIMITED" || scalar(`SELECT count(*) FROM connections WHERE rate_limited_until > now() + interval '1 second'`) != 1 {
		t.Fatalf("rate limit not recorded: %s", conn.Status)
	}
	p.Exec(ctx, `UPDATE polling_streams SET next_poll_at = now()`)
	if claimed, _ := engine.RunDue(ctx, inserter); claimed != 0 {
		t.Fatal("a rate-limited connection must not be polled")
	}
	mock.mu.Lock()
	mock.rateLimit = false
	mock.mu.Unlock()
	time.Sleep(2100 * time.Millisecond)
	poll()
	if scalar(`SELECT count(*) FROM polling_streams WHERE status = 'active'`) != 1 {
		t.Fatal("polling did not resume after the rate limit")
	}

	// Rate-limit reasons (ADR 0027). A burst limit delays only the stream; the
	// connection stays available.
	limit := func(reason string) {
		mock.mu.Lock()
		mock.rateLimit, mock.limitReason = reason != "", reason
		mock.mu.Unlock()
	}
	connID := conn.ID
	limit(jira.ReasonBurst)
	poll()
	if scalar(`SELECT count(*) FROM connections WHERE rate_limited_until > now()`) != 0 ||
		scalar(`SELECT count(*) FROM polling_streams WHERE status = 'failing' AND next_poll_at >= now() + interval '1 second'`) != 1 {
		t.Fatal("a burst limit must back off the stream without pausing the connection")
	}
	limit("")
	poll()
	// A quota pauses the connection, shows the reason, and a request that was
	// already in flight cannot lift the pause.
	limit(jira.ReasonQuotaTenant)
	poll()
	conn = connection.Connection{}
	call("GET", "/api/v1/connections/"+connID, nil, 200, &conn)
	if conn.Status != "RATE_LIMITED" || conn.RateLimitedUntil == nil || conn.RateLimitReason != jira.ReasonQuotaTenant {
		t.Fatalf("quota pause: %+v", conn)
	}
	if err := dbsql.New(p).RecordConnectionOutcome(ctx, dbsql.RecordConnectionOutcomeParams{ID: connID, Status: "CONNECTED"}); err != nil {
		t.Fatal(err)
	}
	if scalar(`SELECT count(*) FROM connections WHERE rate_limited_until > now() AND status = 'RATE_LIMITED' AND rate_limit_reason = 'jira-quota-tenant-based'`) != 1 {
		t.Fatal("an in-flight success lifted the quota pause")
	}
	limit("")
	p.Exec(ctx, `UPDATE connections SET rate_limited_until = now() - interval '1 second'`)
	poll()
	conn = connection.Connection{}
	call("GET", "/api/v1/connections/"+connID, nil, 200, &conn)
	if conn.Status != "CONNECTED" || conn.RateLimitedUntil != nil || conn.RateLimitReason != "" || conn.NearLimitAt != nil {
		t.Fatalf("after the quota: %+v", conn)
	}
	// Near the quota, polling slows down to twice its interval and the connection says so.
	interval := scalar(`SELECT interval_seconds FROM polling_streams`)
	mock.mu.Lock()
	mock.nearLimit = true
	mock.mu.Unlock()
	poll()
	if scalar(`SELECT count(*) FROM polling_streams WHERE next_poll_at > now() + make_interval(secs => $1)`, interval+interval/2) != 1 {
		t.Fatal("polling did not slow down near the quota")
	}
	call("GET", "/api/v1/connections/"+connID, nil, 200, &conn)
	if conn.NearLimitAt == nil {
		t.Fatal("near-limit time not shown")
	}
	mock.mu.Lock()
	mock.nearLimit = false
	mock.mu.Unlock()
	poll()
	if scalar(`SELECT count(*) FROM polling_streams WHERE next_poll_at <= now() + make_interval(secs => $1)`, interval) != 1 {
		t.Fatal("polling did not return to its interval")
	}

	// Restart: the real dispatcher and River workers pick up from the stored checkpoint.
	worker, err := queue.New(p, queue.Config{Workers: 2, Workflows: true, Polling: true, PollingWorkers: 1, Engine: engine})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	t2 := time.Now().Truncate(time.Second)
	mock.add("DEV-9", "To Do", "3", t2, t2)
	call("POST", "/api/v1/polling-streams/"+stream+"/poll", nil, 204, nil)
	waitFor("DEV-9", func() bool { return events(`resource_key = 'DEV-9'`) == 1 })
	stopWorker(t, worker)
	t3 := time.Now().Truncate(time.Second)
	mock.add("DEV-10", "To Do", "3", t3, t3)
	worker, err = queue.New(p, queue.Config{Workers: 2, Workflows: true, Polling: true, PollingWorkers: 1, Engine: engine})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { stopWorker(t, worker) }()
	call("POST", "/api/v1/polling-streams/"+stream+"/poll", nil, 204, nil)
	waitFor("DEV-10", func() bool { return events(`resource_key = 'DEV-10'`) == 1 })
	if events(`resource_key = 'DEV-9'`) != 1 || scalar(`SELECT count(*) FROM event_deliveries d JOIN normalized_events e ON e.id = d.event_id WHERE e.resource_key = 'DEV-9'`) != 1 {
		t.Fatal("events must not repeat after a restart")
	}

	// Routed executions run with the event envelope as input.
	waitFor("executions", func() bool {
		return scalar(`SELECT count(*) FROM workflow_executions WHERE event_id IS NOT NULL AND status <> 'succeeded'`) == 0
	})
	var output string
	if err := p.QueryRow(ctx, `SELECT n.output::text FROM workflow_node_executions n JOIN workflow_executions x ON x.id = n.execution_id
		JOIN normalized_events e ON e.id = x.event_id WHERE e.type = 'jira.issue.transitioned' AND n.node_id = 'summary'`).Scan(&output); err != nil {
		t.Fatal(err)
	}
	if output != `{"changed":["status"],"key":"DEV-2","type":"jira.issue.transitioned"}` {
		t.Fatalf("unexpected workflow output %s", output)
	}

	// Event history, usage and administration.
	var history struct{ Items []polling.EventRecord }
	call("GET", "/api/v1/events?connectionId="+conn.ID, nil, 200, &history)
	if len(history.Items) != events(`true`) || history.Items[0].Source != "polling" {
		t.Fatalf("unexpected event history (%d)", len(history.Items))
	}
	var usage struct{ Items []polling.UsageRow }
	// Include the preceding hourly bucket if the fixture crossed an hour boundary.
	call("GET", "/api/v1/api-usage?hours=2", nil, 200, &usage)
	kinds := map[string]int64{}
	for _, row := range usage.Items {
		kinds[row.Kind] += row.Requests
		if row.Kind == "polling" && row.RateLimited == 0 {
			t.Fatal("rate-limited requests must be counted")
		}
	}
	if kinds["polling"] == 0 || kinds["auth"] == 0 || kinds["test"] == 0 {
		t.Fatalf("unexpected usage %+v", kinds)
	}
	call("POST", "/api/v1/polling-streams/"+stream+"/reset", map[string]any{"checkpoint": time.Now().Add(-time.Hour)}, 409, nil)
	call("POST", "/api/v1/polling-streams/"+stream+"/reset", map[string]any{"checkpoint": time.Now().Add(-time.Hour), "confirm": true}, 204, nil)
	call("DELETE", "/api/v1/workflows/"+priority.ID+"/activation", nil, 204, nil)
	call("GET", "/api/v1/workflows/"+priority.ID+"/activation", nil, 404, nil)
	call("DELETE", "/api/v1/workflows/"+all.ID+"/activation", nil, 204, nil)
	if scalar(`SELECT count(*) FROM polling_streams WHERE status = 'paused'`) != 1 {
		t.Fatal("a stream without subscriptions must pause")
	}
	historical := strings.Replace(trigger(`["jira.issue.created"]`, `[]`), `"interval": 30`, fmt.Sprintf(`"interval": 30, "initialSync": "start_from_date", "startAt": %q`, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)), 1)
	var history1 workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "Backfill", "definition": json.RawMessage(historical)}, 201, &history1)
	call("PUT", "/api/v1/workflows/"+history1.ID+"/activation", map[string]any{"version": 1}, 409, nil)
	call("PUT", "/api/v1/workflows/"+history1.ID+"/activation", map[string]any{"version": 1, "confirmHistorical": true}, 200, nil)

	// Acceptance in the browser: configure a polling trigger visually, activate it and observe its event.
	if *browser {
		// Leave the shared stream without subscribers so that the new issue is routed
		// only after the browser activates its workflow.
		call("DELETE", "/api/v1/workflows/"+history1.ID+"/activation", nil, 204, nil)
		// A poll leased before the deactivation could still record the next issue without subscribers.
		waitFor("in-flight polls", func() bool {
			return scalar(`SELECT count(*) FROM polling_streams WHERE lease_token IS NOT NULL`)+
				scalar(`SELECT count(*) FROM river_job WHERE kind = 'polling.stream' AND state NOT IN ('completed', 'discarded', 'cancelled')`) == 0
		})
		// Dated ahead so that it is created after the browser activates the workflow ("start from now").
		future := time.Now().Add(45 * time.Second)
		mock.add("DEV-20", "To Do", "3", future, future)
		browserCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
		cmd := exec.CommandContext(browserCtx, "npm", "run", "test:e2e", "--", "polling.spec.ts")
		cmd.Dir = "../web"
		cmd.Env = append(os.Environ(), "BRIGHTFLOW_TEST_URL="+srv.URL, "BRIGHTFLOW_TEST_ADMIN_PASSWORD="+password)
		if *browserChannel != "" {
			cmd.Env = append(cmd.Env, "BRIGHTFLOW_BROWSER_CHANNEL="+*browserChannel)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("polling browser test: %v\n%s", err, out)
		}
		t.Log(string(out))
		mock.mu.Lock()
		comments := 0
		for _, issue := range mock.issues {
			if issue.Key == "DEV-20" {
				comments = len(issue.Comments)
			}
		}
		mock.mu.Unlock()
		if comments != 1 {
			t.Fatalf("the browser-built workflow should comment once on DEV-20, got %d", comments)
		}
	}
}
