package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

// The editor fixture validates agent nodes. Dispatch is exercised with a
// database-backed master in agent_test.go.
func init() {
	workflow.Register((&agent.Master{}).Extension())
}

const routingWorkflow = `{
  "schemaVersion": 1,
  "nodes": [
    {"id": "start", "type": "core.trigger", "config": {}},
    {"id": "urgent", "type": "core.condition", "config": {"expression": "input.priority == 'High'"}},
    {"id": "escalate", "type": "core.transform", "config": {"expression": "{'queue': 'oncall', 'key': input.key}"}},
    {"id": "backlog", "type": "core.transform", "config": {"expression": "{'queue': 'triage', 'key': input.key}"}},
    {"id": "labels", "type": "core.forEach", "config": {"items": "input.labels", "expression": "item + '-' + string(index)", "maxItems": 5}},
    {"id": "summary", "type": "core.transform", "config": {"expression": "{'version': 1, 'routed': has(nodes.escalate) ? nodes.escalate.queue : nodes.backlog.queue, 'labels': nodes.labels}"}}
  ],
  "edges": [
    {"from": "start", "to": "urgent"},
    {"from": "urgent", "to": "escalate", "when": "true"},
    {"from": "urgent", "to": "backlog", "when": "false"},
    {"from": "escalate", "to": "labels"},
    {"from": "backlog", "to": "labels"},
    {"from": "labels", "to": "summary"}
  ]
}`

type executionView struct {
	ID        string `json:"id"`
	Version   int32  `json:"version"`
	Status    string `json:"status"`
	ErrorCode string `json:"errorCode"`
	Nodes     []struct {
		NodeID     string          `json:"nodeId"`
		Position   int32           `json:"position"`
		Status     string          `json:"status"`
		Output     json.RawMessage `json:"output"`
		Branch     string          `json:"branch"`
		ErrorCode  string          `json:"errorCode"`
		FinishedAt time.Time       `json:"finishedAt"`
	} `json:"nodes"`
}

func (e executionView) statuses() string {
	parts := make([]string, 0, len(e.Nodes))
	for _, n := range e.Nodes {
		parts = append(parts, n.NodeID+"="+n.Status+n.Branch)
	}
	return strings.Join(parts, " ")
}

func (e executionView) output(id string) string {
	for _, n := range e.Nodes {
		if n.NodeID == id {
			return string(n.Output)
		}
	}
	return ""
}

func startWorker(t *testing.T, ctx context.Context, p *pgxpool.Pool) *river.Client[pgx.Tx] {
	t.Helper()
	client, err := queue.New(p, queue.Config{Workers: 2, Workflows: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return client
}

func stopWorker(t *testing.T, client *river.Client[pgx.Tx]) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := client.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowEngine(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(p)
	password := rand.Text()
	if err := store.CreateAccount(ctx, "admin@example.test", password, "Engineering", "UTC"); err != nil {
		t.Fatal(err)
	}
	session, err := store.Login(ctx, "admin@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	// The HTTP server only enqueues, like the "server" role. Workers start and stop separately.
	inserter, err := queue.Inserter(p)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), nil))
	defer srv.Close()

	call := func(method, path string, body any, want int, out any) string {
		t.Helper()
		var reader io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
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
		return string(data)
	}
	await := func(id string, done func(executionView) bool) executionView {
		t.Helper()
		var view executionView
		for range 300 {
			call("GET", "/api/v1/executions/"+id, nil, 200, &view)
			if done(view) {
				return view
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("execution %s did not reach the expected state: %+v", id, view)
		return view
	}
	finished := func(v executionView) bool { return v.Status == "succeeded" || v.Status == "failed" }

	// Contract and validation.
	var schema struct {
		Schema    map[string]any      `json:"schema"`
		NodeTypes []workflow.NodeType `json:"nodeTypes"`
	}
	call("GET", "/api/v1/workflow-schema", nil, 200, &schema)
	types := map[string]bool{}
	for _, n := range schema.NodeTypes {
		types[n.Type] = n.Trigger
	}
	if schema.Schema["$id"] == nil || !types["core.trigger"] || types["core.transform"] || len(types) < 4 {
		t.Fatalf("unexpected schema response %+v", schema)
	}
	call("POST", "/api/v1/workflow-schema/validate", map[string]json.RawMessage{"definition": json.RawMessage(routingWorkflow)}, 200, nil)
	cyclic := strings.Replace(routingWorkflow, `{"from": "labels", "to": "summary"}`, `{"from": "labels", "to": "summary"}, {"from": "summary", "to": "labels"}`, 1)
	if body := call("POST", "/api/v1/workflows", map[string]any{"name": "Cycle", "definition": json.RawMessage(cyclic)}, 422, nil); !strings.Contains(body, "cycle") {
		t.Fatalf("missing validation detail: %s", body)
	}
	call("GET", "/api/v1/workflows/not-a-uuid", nil, 404, nil)

	// Create version 1 and queue a run while no worker is active.
	var created workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "Incident routing", "definition": json.RawMessage(routingWorkflow)}, 201, &created)
	if created.LatestVersion != 1 {
		t.Fatalf("unexpected workflow %+v", created)
	}
	base := "/api/v1/workflows/" + created.ID
	var pinned executionView
	call("POST", base+"/versions/1/executions", map[string]any{"input": map[string]any{"key": "OPS-1", "priority": "High", "labels": []string{"db", "p1"}}}, 202, &pinned)
	if pinned.Status != "queued" || pinned.Version != 1 {
		t.Fatalf("unexpected queued execution %+v", pinned)
	}
	call("POST", base+"/versions/9/executions", map[string]any{"input": map[string]any{}}, 404, nil)
	call("POST", base+"/versions/1/executions", map[string]any{"input": []int{1}}, 422, nil)

	// Publishing version 2 must not change the queued version 1 run.
	v2 := strings.Replace(routingWorkflow, `'version': 1`, `'version': 2`, 1)
	call("POST", base+"/versions", map[string]any{"baseVersion": 1, "definition": json.RawMessage(v2)}, 201, nil)
	call("POST", base+"/versions", map[string]any{"baseVersion": 1, "definition": json.RawMessage(v2)}, 409, nil)
	var stored workflow.Version
	call("GET", base+"/versions/2", nil, 200, &stored)
	if stored.Version != 2 || !strings.Contains(string(stored.Definition), `'version': 2`) {
		t.Fatalf("unexpected stored version %+v", stored)
	}

	worker := startWorker(t, ctx, p)
	defer func() { stopWorker(t, worker) }()
	view := await(pinned.ID, finished)
	if view.Status != "succeeded" || view.Version != 1 {
		t.Fatalf("pinned run: %+v", view)
	}
	if got := view.statuses(); got != "start=succeeded urgent=succeededtrue escalate=succeeded backlog=skipped labels=succeeded summary=succeeded" {
		t.Fatalf("unexpected node results: %s", got)
	}
	if got := view.output("summary"); got != `{"labels":["db-0","p1-1"],"routed":"oncall","version":1}` {
		t.Fatalf("version 1 output expected, got %s", got)
	}

	// The false branch on version 2.
	var low executionView
	call("POST", base+"/versions/2/executions", map[string]any{"input": map[string]any{"key": "OPS-2", "priority": "Low", "labels": []string{}}}, 202, &low)
	view = await(low.ID, finished)
	if view.statuses() != "start=succeeded urgent=succeededfalse escalate=skipped backlog=succeeded labels=succeeded summary=succeeded" ||
		view.output("summary") != `{"labels":[],"routed":"triage","version":2}` {
		t.Fatalf("false branch run: %s %s", view.statuses(), view.output("summary"))
	}

	// A node failure stops the run and records the error code.
	var failing executionView
	call("POST", base+"/versions/2/executions", map[string]any{"input": map[string]any{"key": "OPS-3", "priority": "High", "labels": []string{"a", "b", "c", "d", "e", "f"}}}, 202, &failing)
	view = await(failing.ID, finished)
	if view.Status != "failed" || view.ErrorCode != "loop_limit_exceeded" || len(view.Nodes) != 5 || view.Nodes[4].ErrorCode != "loop_limit_exceeded" {
		t.Fatalf("failing run: %+v", view)
	}

	// Simulate a crash while storing the last node, then restart the worker.
	for _, stmt := range []string{
		`CREATE FUNCTION fail_summary() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected failure'; END $$`,
		`CREATE TRIGGER fail_summary BEFORE INSERT ON workflow_node_executions FOR EACH ROW WHEN (NEW.node_id = 'summary') EXECUTE FUNCTION fail_summary()`,
	} {
		if _, err := p.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	var resumed executionView
	call("POST", base+"/versions/2/executions", map[string]any{"input": map[string]any{"key": "OPS-4", "priority": "High", "labels": []string{"x"}}}, 202, &resumed)
	before := await(resumed.ID, func(v executionView) bool { return len(v.Nodes) == 5 })
	var attempts int
	for range 100 {
		if err := p.QueryRow(ctx, `SELECT j.attempt FROM river_job j JOIN workflow_executions e ON e.job_id = j.id
			WHERE e.id = $1 AND j.state = 'retryable'`, resumed.ID).Scan(&attempts); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	stopWorker(t, worker)
	// Read the attempt count after the stop; earlier retries may already have failed.
	if err := p.QueryRow(ctx, `SELECT attempt FROM river_job WHERE id = (SELECT job_id FROM workflow_executions WHERE id = $1)`, resumed.ID).Scan(&attempts); err != nil || attempts < 1 {
		t.Fatalf("expected a failed attempt before the restart, got %d (%v)", attempts, err)
	}
	failedAttempts := attempts
	if view := await(resumed.ID, func(executionView) bool { return true }); view.Status != "running" || len(view.Nodes) != 5 {
		t.Fatalf("checkpoint lost while worker stopped: %+v", view)
	}
	if _, err := p.Exec(ctx, `DROP TRIGGER fail_summary ON workflow_node_executions`); err != nil {
		t.Fatal(err)
	}
	worker = startWorker(t, ctx, p)
	after := await(resumed.ID, finished)
	if after.Status != "succeeded" || len(after.Nodes) != 6 || after.output("summary") != `{"labels":["x-0"],"routed":"oncall","version":2}` {
		t.Fatalf("resumed run: %+v", after)
	}
	for i, node := range before.Nodes {
		if !after.Nodes[i].FinishedAt.Equal(node.FinishedAt) || string(after.Nodes[i].Output) != string(node.Output) {
			t.Fatalf("node %s was executed again after restart", node.NodeID)
		}
	}
	if err := p.QueryRow(ctx, `SELECT j.attempt FROM river_job j JOIN workflow_executions e ON e.job_id = j.id WHERE e.id = $1`, resumed.ID).Scan(&attempts); err != nil || attempts != failedAttempts+1 {
		t.Fatalf("expected completion on the attempt after the restart, got %d after %d (%v)", attempts, failedAttempts, err)
	}

	// A run whose job disappeared is reported as interrupted rather than left running.
	var orphan executionView
	stopWorker(t, worker)
	call("POST", base+"/versions/2/executions", map[string]any{"input": map[string]any{"key": "OPS-5", "priority": "Low", "labels": []string{}}}, 202, &orphan)
	if _, err := p.Exec(ctx, `DELETE FROM river_job WHERE id = (SELECT job_id FROM workflow_executions WHERE id = $1)`, orphan.ID); err != nil {
		t.Fatal(err)
	}
	call("GET", "/api/v1/executions/"+orphan.ID, nil, 200, &orphan)
	if orphan.Status != "failed" || orphan.ErrorCode != "execution_interrupted" {
		t.Fatalf("orphaned run: %+v", orphan)
	}
	worker = startWorker(t, ctx, p)

	// Editor drafts: shared, optimistic and allowed to be invalid until publication.
	var draft workflow.Draft
	call("GET", base+"/draft", nil, 200, &draft)
	if draft.Revision != 0 || draft.BaseVersion != 2 || draft.Problem != "" {
		t.Fatalf("unexpected initial draft %+v", draft)
	}
	layout := json.RawMessage(`{"nodes":{"start":{"x":0,"y":0},"urgent":{"x":240,"y":0}}}`)
	call("PUT", base+"/draft", map[string]any{"revision": 0, "baseVersion": 2, "definition": json.RawMessage(cyclic), "layout": layout}, 200, &draft)
	if draft.Revision != 1 || !strings.Contains(draft.Problem, "cycle") {
		t.Fatalf("invalid drafts must be saved with their problem: %+v", draft)
	}
	call("PUT", base+"/draft", map[string]any{"revision": 0, "baseVersion": 2, "definition": json.RawMessage(v2)}, 409, nil)
	call("PUT", base+"/draft", map[string]any{"revision": 1, "baseVersion": 2, "definition": json.RawMessage(v2), "layout": json.RawMessage(`{"nodes":{"a":{"x":"1"}}}`)}, 422, nil)
	call("PUT", base+"/draft", map[string]any{"revision": 1, "baseVersion": 2, "definition": json.RawMessage(`[1]`)}, 422, nil)
	call("POST", base+"/versions", map[string]any{"baseVersion": 2, "definition": json.RawMessage(cyclic), "draftRevision": 1}, 422, nil)
	v3 := strings.Replace(routingWorkflow, `'version': 1`, `'version': 3`, 1)
	call("POST", base+"/versions", map[string]any{"baseVersion": 2, "definition": json.RawMessage(v3), "layout": layout, "draftRevision": 7}, 409, nil)
	var published workflow.Version
	call("POST", base+"/versions", map[string]any{"baseVersion": 2, "definition": json.RawMessage(v3), "layout": layout, "draftRevision": 1}, 201, &published)
	if published.Version != 3 || string(published.Layout) != string(layout) {
		t.Fatalf("unexpected published version %+v", published)
	}
	call("GET", base+"/draft", nil, 200, &draft)
	if draft.Revision != 0 || draft.BaseVersion != 3 || string(draft.Layout) != string(layout) {
		t.Fatalf("publication must clear the draft: %+v", draft)
	}

	var recent struct{ Items []executionView }
	call("GET", base+"/executions", nil, 200, &recent)
	if len(recent.Items) != 5 || recent.Items[0].ID != orphan.ID || len(recent.Items[0].Nodes) != 0 {
		t.Fatalf("unexpected execution list %+v", recent.Items)
	}

	// Live progress over Server-Sent Events.
	var live executionView
	call("POST", base+"/versions/3/executions", map[string]any{"input": map[string]any{"key": "OPS-6", "priority": "High", "labels": []string{"x"}}}, 202, &live)
	stream := func(id string) []executionView {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/v1/executions/"+id+"/events", nil)
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: session})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("unexpected stream response %d %s", res.StatusCode, res.Header.Get("Content-Type"))
		}
		body, err := io.ReadAll(res.Body) // The server closes the stream after a terminal state.
		if err != nil {
			t.Fatal(err)
		}
		var events []executionView
		for _, chunk := range strings.Split(string(body), "\n\n") {
			if data, ok := strings.CutPrefix(chunk, "event: execution\ndata: "); ok {
				var view executionView
				if err := json.Unmarshal([]byte(data), &view); err != nil {
					t.Fatal(err)
				}
				events = append(events, view)
			}
		}
		return events
	}
	events := stream(live.ID)
	if len(events) == 0 || events[len(events)-1].Status != "succeeded" || events[len(events)-1].output("summary") != `{"labels":["x-0"],"routed":"oncall","version":3}` {
		t.Fatalf("unexpected events %+v", events)
	}
	for i := 1; i < len(events); i++ {
		if len(events[i].Nodes) < len(events[i-1].Nodes) {
			t.Fatalf("events went backwards: %+v", events)
		}
	}
	if again := stream(live.ID); len(again) != 1 {
		t.Fatalf("a finished execution must produce one snapshot, got %d", len(again))
	}
	call("GET", "/api/v1/executions/00000000-0000-0000-0000-000000000000/events", nil, 404, nil)

	var page workflow.WorkflowPage
	call("GET", "/api/v1/workflows", nil, 200, &page)
	if len(page.Items) != 1 || page.Items[0].LatestVersion != 3 {
		t.Fatalf("unexpected page %+v", page)
	}
	var audits int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action LIKE 'workflow.%'`).Scan(&audits); err != nil || audits != 9 {
		t.Fatalf("expected 9 workflow audit entries, got %d (%v)", audits, err)
	}

	// Phase 4 acceptance: build, validate, publish and run a workflow in the browser.
	if *browser {
		browserCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(browserCtx, "npm", "run", "test:e2e", "--", "workflows.spec.ts", "navigation.spec.ts", "overview.spec.ts")
		cmd.Dir = "../web"
		cmd.Env = append(os.Environ(), "BRIGHTFLOW_TEST_URL="+srv.URL, "BRIGHTFLOW_TEST_ADMIN_PASSWORD="+password)
		if *browserChannel != "" {
			cmd.Env = append(cmd.Env, "BRIGHTFLOW_BROWSER_CHANNEL="+*browserChannel)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("workflow browser test: %v\n%s", err, out)
		}
		t.Log(string(out))
	}

	t.Run("list_search_pagination_and_rename", func(t *testing.T) {
		var page workflow.WorkflowPage
		call("GET", "/api/v1/workflows?q="+url.QueryEscape(created.Name), nil, 200, &page)
		if len(page.Items) != 1 || page.Items[0].ID != created.ID || page.Items[0].LastExecution == nil || page.Items[0].LastExecution.Status != "succeeded" {
			t.Fatalf("expected lastExecution on listed workflow, got %+v", page.Items)
		}
		target := page.Items[0]

		// Validation errors (empty and >120 chars).
		call("PATCH", "/api/v1/workflows/"+target.ID, map[string]string{"name": "   "}, 422, nil)
		call("PATCH", "/api/v1/workflows/"+target.ID, map[string]string{"name": strings.Repeat("a", 121)}, 422, nil)

		// Viewer cannot rename.
		if err := store.CreateAccount(ctx, "viewer-rename@example.test", password, "ViewerWS", "UTC"); err != nil {
			t.Fatal(err)
		}
		var wsID, viewerID string
		if err := p.QueryRow(ctx, `SELECT id FROM workspaces WHERE name = 'Engineering'`).Scan(&wsID); err != nil {
			t.Fatal(err)
		}
		if err := p.QueryRow(ctx, `SELECT id FROM users WHERE email = 'viewer-rename@example.test'`).Scan(&viewerID); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Exec(ctx, `DELETE FROM workspace_members WHERE user_id = $1`, viewerID); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'Viewer')`, wsID, viewerID); err != nil {
			t.Fatal(err)
		}
		viewerSession, err := store.Login(ctx, "viewer-rename@example.test", password)
		if err != nil {
			t.Fatal(err)
		}

		req, _ := http.NewRequestWithContext(ctx, "PATCH", srv.URL+"/api/v1/workflows/"+target.ID, strings.NewReader(`{"name":"Nope"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: viewerSession})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("expected 403 for Viewer rename, got %d", res.StatusCode)
		}

		// Rename succeeds and writes audit log.
		var renamed workflow.Workflow
		call("PATCH", "/api/v1/workflows/"+target.ID, map[string]string{"name": "Morning ping"}, 200, &renamed)
		if renamed.Name != "Morning ping" {
			t.Fatalf("unexpected renamed workflow %+v", renamed)
		}
		var renameAudits int
		if err := p.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'workflow.renamed' AND resource_id = $1`, target.ID).Scan(&renameAudits); err != nil || renameAudits != 1 {
			t.Fatalf("expected 1 workflow.renamed audit log, got %d (%v)", renameAudits, err)
		}

		// LIKE wildcards in q are escaped.
		var searchRes workflow.WorkflowPage
		call("GET", "/api/v1/workflows?q="+url.QueryEscape("%"), nil, 200, &searchRes)
		if len(searchRes.Items) != 0 {
			t.Fatalf("expected 0 matches for literal %%, got %d", len(searchRes.Items))
		}
		call("GET", "/api/v1/workflows?q=ping", nil, 200, &searchRes)
		if len(searchRes.Items) != 1 || searchRes.Items[0].ID != target.ID {
			t.Fatalf("expected Morning ping match, got %+v", searchRes.Items)
		}

		// Create 52 more workflows and verify alphabetical pagination without duplicates.
		for i := range 52 {
			var created workflow.Workflow
			call("POST", "/api/v1/workflows", map[string]any{
				"name":       fmt.Sprintf("Batch %02d", i),
				"definition": map[string]any{"schemaVersion": 1, "nodes": []any{map[string]any{"id": "start", "type": "core.trigger", "config": map[string]any{}}}, "edges": []any{}},
			}, 201, &created)
		}
		seen := map[string]bool{}
		var names []string
		cursor := ""
		for {
			path := "/api/v1/workflows"
			if cursor != "" {
				path += "?cursor=" + url.QueryEscape(cursor)
			}
			var p2 workflow.WorkflowPage
			call("GET", path, nil, 200, &p2)
			for _, item := range p2.Items {
				if seen[item.ID] {
					t.Fatalf("duplicate workflow id %s across pages", item.ID)
				}
				seen[item.ID] = true
				names = append(names, strings.ToLower(item.Name))
			}
			if p2.Next == "" {
				break
			}
			cursor = p2.Next
		}
		if len(seen) < 53 {
			t.Fatalf("expected at least 53 workflows across pages, got %d", len(seen))
		}
		for i := 1; i < len(names); i++ {
			if names[i] < names[i-1] {
				t.Fatalf("workflows not sorted by lower(name): %q before %q", names[i-1], names[i])
			}
		}
	})
}
