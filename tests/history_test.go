package tests

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// TestExecutionHistoryAndHealth covers the workspace execution history and the
// system health report.
func TestExecutionHistoryAndHealth(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	inserter, _ := queue.Inserter(p)
	store := auth.NewStore(p)
	password := rand.Text()
	if err := store.CreateAccount(ctx, "admin@example.test", password, "Engineering", "UTC"); err != nil {
		t.Fatal(err)
	}
	session, _ := store.Login(ctx, "admin@example.test", password)
	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), polling.NewManager(p, nil, inserter)))
	defer srv.Close()
	get := func(path string, want int, out any) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: session})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("GET %s: got %d want %d: %s", path, res.StatusCode, want, data)
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := p.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}

	// Two workflows: "Alpha" with 55 manual runs, "Beta" with one failed event run.
	var workspace, user string
	p.QueryRow(ctx, `SELECT id FROM workspaces`).Scan(&workspace)
	p.QueryRow(ctx, `SELECT id FROM users`).Scan(&user)
	definition := `{"schemaVersion":1,"nodes":[{"id":"a","type":"core.transform","config":{"expression":"input"}}],"edges":[]}`
	for _, w := range []struct{ id, name string }{
		{"aaaaaaaa-0000-4000-8000-000000000001", "Alpha"}, {"bbbbbbbb-0000-4000-8000-000000000001", "Beta"},
	} {
		exec(`INSERT INTO workflows (id, workspace_id, name, latest_version) VALUES ($1, $2, $3, 1)`, w.id, workspace, w.name)
		exec(`INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, published_by) VALUES ($1, $2, 1, $3, $4)`,
			workspace, w.id, definition, user)
	}
	exec(`INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, status, created_at, started_at, finished_at)
		SELECT gen_random_uuid(), $1, 'aaaaaaaa-0000-4000-8000-000000000001', 1, $2, 1000 + n, '{}', 'succeeded',
		       now() - make_interval(mins => n), now() - make_interval(mins => n), now() - make_interval(mins => n) + interval '2 seconds'
		FROM generate_series(1, 55) n`, workspace, user)
	var event string
	if err := p.QueryRow(ctx, `INSERT INTO normalized_events (workspace_id, connector, source, type, resource_id, resource_key, occurred_at, deduplication_key, payload, changes)
		VALUES ($1, 'jira', 'polling', 'jira.issue.created', '10001', 'DEV-1', now(), 'k1', '{}', '[]') RETURNING id`, workspace).Scan(&event); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, status, error_code, event_id, trigger_kind)
		VALUES ('bbbbbbbb-0000-4000-8000-0000000000e1', $1, 'bbbbbbbb-0000-4000-8000-000000000001', 1, $2, 999, '{}', 'failed', 'expression_failed', $3, 'event')`,
		workspace, user, event)
	exec(`INSERT INTO workflow_node_executions (execution_id, position, node_id, status, error_code, finished_at)
		VALUES ('bbbbbbbb-0000-4000-8000-0000000000e1', 0, 'a', 'failed', 'expression_failed', now())`)

	// Newest first, 50 per page, then the remaining 6 on the next page.
	var page workflow.ExecutionHistory
	get("/api/v1/executions", 200, &page)
	if len(page.Items) != 50 || page.Next == "" {
		t.Fatalf("first page: %d items, next %q", len(page.Items), page.Next)
	}
	first := page.Items[0]
	if first.WorkflowName != "Beta" || first.Status != "failed" || first.FailedNode != "a" ||
		first.Trigger != (workflow.Trigger{Kind: "event", Connector: "jira", Type: "jira.issue.created", Resource: "DEV-1"}) {
		t.Fatalf("unexpected newest execution %+v", first)
	}
	if page.Items[1].Trigger.Kind != "manual" || page.Items[1].WorkflowName != "Alpha" || page.Items[1].FinishedAt == nil {
		t.Fatalf("unexpected manual execution %+v", page.Items[1])
	}
	seen := map[string]bool{}
	for _, item := range page.Items {
		seen[item.ID] = true
	}
	var rest workflow.ExecutionHistory
	get("/api/v1/executions?cursor="+page.Next, 200, &rest)
	if len(rest.Items) != 6 || rest.Next != "" {
		t.Fatalf("second page: %d items, next %q", len(rest.Items), rest.Next)
	}
	for _, item := range rest.Items {
		if seen[item.ID] {
			t.Fatalf("execution %s appears on both pages", item.ID)
		}
	}

	// Filters.
	var filtered workflow.ExecutionHistory
	get("/api/v1/executions?status=failed", 200, &filtered)
	if len(filtered.Items) != 1 || filtered.Items[0].WorkflowName != "Beta" {
		t.Fatalf("status filter: %+v", filtered.Items)
	}
	get("/api/v1/executions?workflowId=bbbbbbbb-0000-4000-8000-000000000001&status=succeeded", 200, &filtered)
	if len(filtered.Items) != 0 {
		t.Fatalf("combined filter: %+v", filtered.Items)
	}
	for _, bad := range []string{"?status=done", "?workflowId=nope", "?cursor=%25%25", "?cursor=bm90LWEtY3Vyc29y"} {
		get("/api/v1/executions"+bad, 422, nil)
	}

	// Once retention removes the event the run is still reported as event-triggered.
	exec(`DELETE FROM normalized_events WHERE id = $1`, event)
	get("/api/v1/executions?status=failed", 200, &filtered)
	if filtered.Items[0].Trigger != (workflow.Trigger{Kind: "event"}) {
		t.Fatalf("trigger after retention: %+v", filtered.Items[0].Trigger)
	}

	// Health without a worker process: workers are offline, polling is disabled.
	check := func(report system.Health, name string) system.Check {
		t.Helper()
		for _, c := range report.Checks {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("missing check %s", name)
		return system.Check{}
	}
	var report system.Health

	// The queue check of a workspace counts only jobs running its own work.
	// Jobs are scheduled for tomorrow so no worker picks them up.
	var other string
	if err := p.QueryRow(ctx, `INSERT INTO workspaces (name, timezone) VALUES ('Other', 'UTC') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO workflows (id, workspace_id, name, latest_version) VALUES ('cccccccc-0000-4000-8000-000000000001', $1, 'Other', 1)`, other)
	exec(`INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, published_by) VALUES ($1, 'cccccccc-0000-4000-8000-000000000001', 1, $2, $3)`,
		other, definition, user)
	exec(`INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, status)
		VALUES ('cccccccc-0000-4000-8000-0000000000e1', $1, 'cccccccc-0000-4000-8000-000000000001', 1, $2, 5000, '{}', 'queued')`, other, user)
	for _, job := range []struct {
		id   int64
		kind string
	}{{999, "workflow.execute.v1"}, {5000, "workflow.execute.v1"}, {5001, "maintenance.retention"}, {5002, "maintenance.retention"}} {
		exec(`INSERT INTO river_job (id, kind, args, max_attempts, state, scheduled_at) VALUES ($1, $2, '{}', 1, 'scheduled', now() + interval '1 day')`, job.id, job.kind)
	}
	get("/api/v1/system/health", 200, &report)
	tenant := check(report, "queue")
	if tenant.Values["scheduled"] != float64(1) || tenant.Values["available"] != float64(0) {
		t.Fatalf("tenant queue counts other workspaces' or instance jobs: %+v", tenant)
	}
	if _, ok := check(report, "database").Values["schemaVersion"]; ok {
		t.Fatal("tenant health reports the instance schema version")
	}
	instance, err := system.New(p, false).Health(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if check(instance, "queue").Values["scheduled"] != int64(4) || check(instance, "database").Values["schemaVersion"] == nil {
		t.Fatalf("operator health %+v", instance)
	}
	exec(`DELETE FROM river_job WHERE id IN (999, 5000, 5001, 5002)`)
	exec(`DELETE FROM workflow_executions WHERE workspace_id = $1`, other)

	get("/api/v1/system/health", 200, &report)
	if report.Status != system.Error || check(report, "queue").Reason != "workers_offline" ||
		check(report, "polling").Status != system.Off || check(report, "database").Status != system.OK {
		t.Fatalf("unexpected health %+v", report)
	}
	executions := check(report, "executions")
	if executions.Values["failed"] != float64(1) || executions.Values["succeeded"] != float64(55) || executions.Status != system.OK {
		t.Fatalf("execution counts %+v", executions)
	}

	// A stalled run and a late schedule are warnings.
	exec(`UPDATE workflow_executions SET status = 'running', created_at = now() - interval '2 hours'
		WHERE id = 'bbbbbbbb-0000-4000-8000-0000000000e1'`)
	exec(`INSERT INTO schedule_subscriptions (workflow_id, workspace_id, version, node_id, cron, time_zone, next_run_at, activated_by)
		VALUES ('aaaaaaaa-0000-4000-8000-000000000001', $1, 1, 'a', '@hourly', 'UTC', now() - interval '10 minutes', $2)`, workspace, user)

	// Starting a worker client brings the queue check back once it holds leadership.
	worker, err := queue.New(p, queue.Config{Workers: 1, Workflows: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { stopWorker(t, worker) }()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		get("/api/v1/system/health", 200, &report)
		if check(report, "queue").Values["workersOnline"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("workers never reported online: %+v", check(report, "queue"))
		}
	}
	if check(report, "executions").Reason != "executions_stalled" || report.Status != system.Warning {
		t.Fatalf("stalled run not reported: %+v", report)
	}
	// The worker's schedule dispatcher may already have caught up; either way the check ran.
	if s := check(report, "schedules"); s.Values["schedules"] != float64(1) {
		t.Fatalf("schedule check %+v", s)
	}
}
