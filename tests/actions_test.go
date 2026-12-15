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
	"strings"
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
	"github.com/riverqueue/river/rivertype"
)

// fastRetry retries failed jobs after a short fixed delay instead of River's backoff.
type fastRetry struct{}

func (fastRetry) NextRetry(*rivertype.JobRow) time.Time {
	return time.Now().Add(200 * time.Millisecond)
}

func TestJiraActions(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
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
		copy := req.Clone(req.Context())
		copy.URL.Host = target.Host
		return upstream.Client().Transport.RoundTrip(copy)
	}))
	var rawKey [32]byte
	rand.Read(rawKey[:])
	key, _ := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	connections := connection.New(p, key, client)
	integrations.Configure(p, connections)
	defer integrations.Configure(nil, nil)
	opts := polling.DefaultOptions()
	opts.MinInterval, opts.LoopLimit = 30*time.Second, 3
	engine := polling.New(p, connections, opts)
	inserter, _ := queue.Inserter(p)
	store := auth.NewStore(p)
	password := rand.Text()
	if err := store.CreateAccount(ctx, "admin@example.test", password, "Engineering", "UTC"); err != nil {
		t.Fatal(err)
	}
	session, _ := store.Login(ctx, "admin@example.test", password)
	srv := httptest.NewServer(server.New(store, web.Assets(), false, connections, workflow.New(p, inserter), polling.NewManager(p, engine, inserter)))
	defer srv.Close()
	worker, err := queue.New(p, queue.Config{Workers: 4, Workflows: true, RetryPolicy: fastRetry{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { stopWorker(t, worker) }()

	call := func(method, path string, body any, want int, out any) {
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
			json.Unmarshal(data, out)
		}
	}
	scalar := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	settle := func() {
		t.Helper()
		for deadline := time.Now().Add(60 * time.Second); scalar(`SELECT count(*) FROM workflow_executions WHERE status IN ('queued','running')`) > 0; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("executions did not finish")
			}
		}
	}
	poll := func() {
		t.Helper()
		p.Exec(ctx, `UPDATE polling_streams SET next_poll_at = now()`)
		if _, err := engine.RunDue(ctx, inserter); err != nil {
			t.Fatal(err)
		}
		settle()
	}
	find := func(key string) *mockIssue {
		mock.mu.Lock()
		defer mock.mu.Unlock()
		for _, i := range mock.issues {
			if i.Key == key {
				return i
			}
		}
		t.Fatalf("no issue %s", key)
		return nil
	}
	issue := func(key string) mockIssue {
		mock.mu.Lock()
		defer mock.mu.Unlock()
		for _, i := range mock.issues {
			if i.Key == key {
				return *i
			}
		}
		t.Fatalf("no issue %s", key)
		return mockIssue{}
	}

	var conn connection.Connection
	call("POST", "/api/v1/connections", map[string]any{"name": "Jira", "authType": "oauth_client_credentials", "cloudId": mockCloud, "clientId": mockClientID, "clientSecret": mockSecret}, 201, &conn)
	call("POST", "/api/v1/connections/"+conn.ID+"/test", nil, 200, nil)
	trigger := func(events string, extra string) string {
		return fmt.Sprintf(`{"id": "jira", "type": "jira.trigger", "config": {"connectionId": %q, "events": %s, "jql": "project = DEV", "interval": 30%s}}`, conn.ID, events, extra)
	}
	action := func(id, typ, config string) string {
		return fmt.Sprintf(`{"id": %q, "type": %q, "config": {"connectionId": %q, "issue": "input.resourceKey", %s}}`, id, typ, conn.ID, config)
	}
	create := func(name string, nodes []string, edges string) workflow.Workflow {
		t.Helper()
		var w workflow.Workflow
		doc := `{"schemaVersion": 1, "nodes": [` + strings.Join(nodes, ",") + `], "edges": [` + edges + `]}`
		call("POST", "/api/v1/workflows", map[string]any{"name": name, "definition": json.RawMessage(doc)}, 201, &w)
		call("PUT", "/api/v1/workflows/"+w.ID+"/activation", map[string]any{"version": 1}, 200, nil)
		return w
	}
	call("POST", "/api/v1/workflows", map[string]any{"name": "Bad", "definition": json.RawMessage(`{"schemaVersion":1,"nodes":[` + trigger(`["jira.issue.created"]`, "") + `,` +
		action("c", "jira.addComment", `"text": "1 +"`) + `],"edges":[{"from":"jira","to":"c"}]}`)}, 422, nil)

	triage := create("Triage", []string{
		trigger(`["jira.issue.created"]`, ""),
		action("comment", "jira.addComment", `"text": "'Triaged by BrightFlow: ' + input.resourceKey"`),
		action("start", "jira.transitionIssue", `"targetStatus": "'In Progress'"`),
		action("label", "jira.updateIssue", `"fields": "{'labels': ['triaged']}"`),
		`{"id": "summary", "type": "core.transform", "config": {"expression": "{'comment': nodes.comment.commentId, 'status': nodes.start.status, 'reconciled': nodes.comment.reconciled}"}}`,
	}, `{"from":"jira","to":"comment"},{"from":"comment","to":"start"},{"from":"start","to":"label"},{"from":"label","to":"summary"}`)
	watcher := create("Watcher", []string{trigger(`["jira.issue.updated","jira.issue.transitioned"]`, "")}, ``)
	time.Sleep(1100 * time.Millisecond)

	// Uncertain writes are reconciled, never blindly repeated.
	mock.mu.Lock()
	mock.commentFailAfterApply, mock.transitionFailBefore = 1, 1
	mock.mu.Unlock()
	now := time.Now().Truncate(time.Second)
	mock.add("DEV-1", "To Do", "3", now, now)
	poll()
	dev1 := issue("DEV-1")
	if len(dev1.Comments) != 1 || dev1.Status != "In Progress" || strings.Join(dev1.Labels, ",") != "triaged" {
		t.Fatalf("actions not applied exactly once: comments=%d status=%s labels=%v", len(dev1.Comments), dev1.Status, dev1.Labels)
	}
	var status, output string
	p.QueryRow(ctx, `SELECT x.status, n.output::text FROM workflow_executions x JOIN workflow_node_executions n ON n.execution_id = x.id
		WHERE x.workflow_id = $1 AND n.node_id = 'summary'`, triage.ID).Scan(&status, &output)
	if status != "succeeded" || output != `{"comment":"20000","reconciled":true,"status":"In Progress"}` {
		t.Fatalf("unexpected triage result %s %s", status, output)
	}
	if scalar(`SELECT attempts FROM workflow_action_attempts WHERE node_id = 'comment'`) != 2 ||
		scalar(`SELECT attempts FROM workflow_action_attempts WHERE node_id = 'start'`) != 2 ||
		scalar(`SELECT count(*) FROM workflow_action_attempts WHERE state = 'succeeded'`) != 3 {
		t.Fatal("expected one reconciled comment, one re-sent transition and three succeeded attempts")
	}

	// BrightFlow's own changes are recognised and not delivered; a person's change is.
	poll()
	if scalar(`SELECT count(*) FROM normalized_events WHERE resource_key = 'DEV-1' AND origin = 'brightflow'`) == 0 {
		t.Fatal("own writes must be recognised when polled back")
	}
	if scalar(`SELECT count(*) FROM workflow_executions WHERE workflow_id = $1`, watcher.ID) != 0 ||
		scalar(`SELECT count(*) FROM event_deliveries WHERE workflow_id = $1 AND suppressed = 'self_caused'`, watcher.ID) == 0 {
		t.Fatal("self-caused changes must be suppressed")
	}
	time.Sleep(10 * time.Millisecond)
	mock.update(find("DEV-1"), func(i *mockIssue) { i.Priority, i.Updated = "1", time.Now().Truncate(time.Millisecond) })
	poll()
	if scalar(`SELECT count(*) FROM workflow_executions WHERE workflow_id = $1 AND status = 'succeeded'`, watcher.ID) != 1 {
		t.Fatal("an external change must start the watcher")
	}

	// A permanent failure ends the execution after the earlier action succeeded.
	now = time.Now().Truncate(time.Second)
	mock.add("DEV-2", "Done", "3", now, now)
	poll()
	var code string
	p.QueryRow(ctx, `SELECT x.error_code FROM workflow_executions x JOIN normalized_events e ON e.id = x.event_id WHERE e.resource_key = 'DEV-2' AND x.workflow_id = $1`, triage.ID).Scan(&code)
	if code != "transition_unavailable" || len(issue("DEV-2").Comments) != 1 {
		t.Fatalf("expected transition_unavailable after one comment, got %q", code)
	}

	// Rate limiting postpones a write until Retry-After; the retry then succeeds.
	mock.mu.Lock()
	mock.updateRateLimited = 1
	mock.mu.Unlock()
	now = time.Now().Truncate(time.Second)
	mock.add("DEV-3", "To Do", "3", now, now)
	poll()
	if issue("DEV-3").Status != "In Progress" || strings.Join(issue("DEV-3").Labels, ",") != "triaged" {
		t.Fatal("rate-limited update did not complete")
	}

	// A crash after the write but before its result is stored: the retry reconciles instead of commenting twice.
	for _, stmt := range []string{
		// Sequences are not rolled back with the failing transaction, so this fails exactly once.
		`CREATE SEQUENCE fail_once`,
		`CREATE FUNCTION fail_comment_once() RETURNS trigger LANGUAGE plpgsql AS $$
		 BEGIN IF nextval('fail_once') = 1 THEN RAISE EXCEPTION 'injected crash'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER fail_comment_once BEFORE INSERT ON workflow_node_executions FOR EACH ROW WHEN (NEW.node_id = 'comment') EXECUTE FUNCTION fail_comment_once()`,
	} {
		if _, err := p.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	now = time.Now().Truncate(time.Second)
	mock.add("DEV-4", "To Do", "3", now, now)
	poll()
	p.Exec(ctx, `DROP TRIGGER fail_comment_once ON workflow_node_executions`)
	if scalar(`SELECT attempts FROM workflow_action_attempts a JOIN workflow_executions x ON x.id = a.execution_id
		JOIN normalized_events e ON e.id = x.event_id WHERE e.resource_key = 'DEV-4' AND a.node_id = 'comment'`) != 2 {
		t.Fatal("the injected crash did not force a second attempt")
	}
	if len(issue("DEV-4").Comments) != 1 || issue("DEV-4").Status != "In Progress" {
		t.Fatalf("crash recovery wrote %d comments", len(issue("DEV-4").Comments))
	}

	// Workflows that react to their own changes stop at the loop limit.
	looper := create("Looper", []string{
		trigger(`["jira.issue.updated"]`, `, "includeSelfChanges": true`),
		action("note", "jira.addComment", `"text": "'Seen ' + input.resourceKey"`),
	}, `{"from":"jira","to":"note"}`)
	time.Sleep(1100 * time.Millisecond)
	mock.update(find("DEV-3"), func(i *mockIssue) { i.Priority, i.Updated = "2", time.Now().Truncate(time.Millisecond) })
	for range 6 {
		time.Sleep(10 * time.Millisecond)
		poll()
	}
	runs := scalar(`SELECT count(*) FROM workflow_executions x JOIN normalized_events e ON e.id = x.event_id WHERE x.workflow_id = $1 AND e.resource_key = 'DEV-3'`, looper.ID)
	if runs != 3 || scalar(`SELECT count(*) FROM event_deliveries WHERE workflow_id = $1 AND suppressed = 'loop_limit'`, looper.ID) == 0 {
		t.Fatalf("loop limit not enforced: %d runs", runs)
	}

	// Manual runs use the same actions.
	now = time.Now().Truncate(time.Second)
	mock.add("DEV-9", "To Do", "3", now, now)
	call("DELETE", "/api/v1/workflows/"+triage.ID+"/activation", nil, 204, nil)
	var manual struct{ ID string }
	call("POST", "/api/v1/workflows/"+triage.ID+"/versions/1/executions", map[string]any{"input": map[string]any{"resourceKey": "DEV-9"}}, 202, &manual)
	settle()
	if issue("DEV-9").Status != "In Progress" || scalar(`SELECT count(*) FROM api_request_metrics WHERE kind = 'action'`) == 0 {
		t.Fatal("manual run did not perform the actions or record usage")
	}
	if mock.writes.Load() == 0 {
		t.Fatal("no writes observed")
	}

	// A permanent action failure on a step that continues on error takes the
	// error branch, which sees the code, and the execution succeeds (ADR 0025).
	var fallback workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "Fallback", "definition": json.RawMessage(`{"schemaVersion": 1, "nodes": [
	  {"id": "start", "type": "core.trigger", "config": {}},
	  ` + action("move", "jira.transitionIssue", `"targetStatus": "'Nowhere'"`)[:len(action("move", "jira.transitionIssue", `"targetStatus": "'Nowhere'"`))-1] + `, "onError": "continue"},
	  ` + action("after", "jira.addComment", `"text": "'Moved ' + input.resourceKey"`) + `,
	  ` + action("explain", "jira.addComment", `"text": "'Could not move: ' + nodes.move.error"`) + `
	], "edges": [{"from": "start", "to": "move"}, {"from": "move", "to": "after"}, {"from": "move", "to": "explain", "when": "error"}]}`)}, 201, &fallback)
	comments := len(issue("DEV-9").Comments)
	call("POST", "/api/v1/workflows/"+fallback.ID+"/versions/1/executions", map[string]any{"input": map[string]any{"resourceKey": "DEV-9"}}, 202, &manual)
	settle()
	var moveStatus, moveBranch, moveOutput string
	p.QueryRow(ctx, `SELECT x.status, n.status, n.branch, n.output::text FROM workflow_executions x JOIN workflow_node_executions n ON n.execution_id = x.id
		WHERE x.id = $1 AND n.node_id = 'move'`, manual.ID).Scan(&status, &moveStatus, &moveBranch, &moveOutput)
	if status != "succeeded" || moveStatus != "failed" || moveBranch != "error" || !strings.Contains(moveOutput, `"error":"transition_unavailable"`) {
		t.Fatalf("continue on error: execution %s, move %s/%s %s", status, moveStatus, moveBranch, moveOutput)
	}
	if got := issue("DEV-9").Comments; len(got) != comments+1 || !strings.Contains(fmt.Sprint(got[len(got)-1]), "Could not move: transition_unavailable") {
		t.Fatalf("error branch comment missing: %v", got)
	}
	if scalar(`SELECT count(*) FROM workflow_node_executions WHERE execution_id = $1 AND node_id = 'after' AND status = 'skipped'`, manual.ID) != 1 {
		t.Fatal("the normal path must be skipped after a handled failure")
	}
	var history struct {
		Items []struct {
			ID         string `json:"id"`
			FailedNode string `json:"failedNode"`
		} `json:"items"`
	}
	call("GET", "/api/v1/executions?workflowId="+fallback.ID, nil, 200, &history)
	if len(history.Items) != 1 || history.Items[0].FailedNode != "" {
		t.Fatalf("a handled failure must not be reported as the failed step: %+v", history.Items)
	}
	// Migrations 00025 and 00026 roll back with a handled failure stored and apply again.
	if err := database.MigrateTo(ctx, p, 24); err != nil {
		t.Fatal(err)
	}
	if scalar(`SELECT count(*) FROM workflow_node_executions WHERE branch = 'error'`) != 0 {
		t.Fatal("rollback must clear the error branch")
	}
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
}
