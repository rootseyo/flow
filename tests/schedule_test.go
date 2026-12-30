package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
	"github.com/riverqueue/river"
)

func TestScheduleTrigger(t *testing.T) {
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
	// No credential key: polling is disabled, schedules still work.
	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), polling.NewManager(p, nil, inserter)))
	defer srv.Close()
	worker, err := queue.New(p, queue.Config{Workers: 2, Workflows: true, RetryPolicy: fastRetry{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { stopWorker(t, worker) }()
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
			json.Unmarshal(data, out)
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
	definition := func(cron string) json.RawMessage {
		return json.RawMessage(`{"schemaVersion": 1, "nodes": [
		  {"id": "tick", "type": "core.schedule", "config": {"cron": "` + cron + `", "timeZone": "Asia/Seoul"}},
		  {"id": "out", "type": "core.transform", "config": {"expression": "{'type': input.type, 'source': input.source, 'cron': input.payload.cron}"}}
		], "edges": [{"from": "tick", "to": "out"}]}`)
	}
	for _, bad := range []string{"* * * * * *", "@every 10s", "61 * * * *"} {
		if body := call("POST", "/api/v1/workflows", map[string]any{"name": "Bad", "definition": definition(bad)}, 422, nil); !strings.Contains(body, "invalid_workflow") {
			t.Fatalf("cron %q: %s", bad, body)
		}
	}
	var w workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "Every five minutes", "definition": definition("*/5 * * * *")}, 201, &w)
	var activation polling.Activation
	call("PUT", "/api/v1/workflows/"+w.ID+"/activation", map[string]any{"version": 1}, 200, &activation)
	if activation.Kind != "schedule" || activation.NextRunAt == nil || activation.NextRunAt.Minute()%5 != 0 || activation.NextRunAt.Second() != 0 {
		t.Fatalf("unexpected activation %+v", activation)
	}
	call("GET", "/api/v1/workflows/"+w.ID+"/activation", nil, 200, &activation)
	if activation.Cron != "*/5 * * * *" || activation.TimeZone != "Asia/Seoul" {
		t.Fatalf("unexpected stored activation %+v", activation)
	}

	// Two dispatchers racing on a due tick start one run.
	engine := schedule.New(p, quota.Limits{})
	p.Exec(ctx, `UPDATE schedule_subscriptions SET next_run_at = now() - interval '1 second'`)
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := engine.RunDue(ctx, inserter)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			total += n
			mu.Unlock()
		}()
	}
	wg.Wait()
	if total != 1 || scalar(`SELECT count(*) FROM workflow_executions WHERE workflow_id = $1`, w.ID) != 1 {
		t.Fatalf("expected one run, started %d", total)
	}
	if scalar(`SELECT count(*) FROM schedule_subscriptions WHERE next_run_at > now()`) != 1 {
		t.Fatal("the schedule must advance past now")
	}

	// Missed ticks are not replayed: one run, then the next future tick.
	p.Exec(ctx, `UPDATE schedule_subscriptions SET next_run_at = now() - interval '3 hours'`)
	if n, _ := engine.RunDue(ctx, inserter); n != 1 {
		t.Fatalf("expected one catch-up run, got %d", n)
	}
	for deadline := time.Now().Add(30 * time.Second); scalar(`SELECT count(*) FROM workflow_executions WHERE status <> 'succeeded'`) > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("scheduled runs did not finish")
		}
	}
	var output string
	p.QueryRow(ctx, `SELECT output::text FROM workflow_node_executions WHERE node_id = 'out' LIMIT 1`).Scan(&output)
	if output != `{"cron":"*/5 * * * *","source":"schedule","type":"schedule.tick"}` {
		t.Fatalf("unexpected output %s", output)
	}

	// The periodic dispatcher is registered on worker clients.
	p.Exec(ctx, `UPDATE schedule_subscriptions SET next_run_at = now() - interval '1 second'`)
	if _, err := worker.Insert(ctx, schedule.DispatchArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); scalar(`SELECT count(*) FROM workflow_executions WHERE workflow_id = $1`, w.ID) != 3; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the dispatcher job did not start the schedule")
		}
	}

	// Polling triggers need the credential key; schedules do not.
	jiraTrigger := `{"schemaVersion":1,"nodes":[{"id":"j","type":"jira.trigger","config":{"connectionId":"4af75a2c-00c3-4f2c-a627-2514fcb6cfa1","events":["jira.issue.created"],"jql":"project = DEV","interval":300}}],"edges":[]}`
	var polled workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "Polling", "definition": json.RawMessage(jiraTrigger)}, 201, &polled)
	call("PUT", "/api/v1/workflows/"+polled.ID+"/activation", map[string]any{"version": 1}, 503, nil)
	call("GET", "/api/v1/polling-streams", nil, 503, nil)
	call("GET", "/api/v1/events", nil, 200, nil)

	call("DELETE", "/api/v1/workflows/"+w.ID+"/activation", nil, 204, nil)
	call("GET", "/api/v1/workflows/"+w.ID+"/activation", nil, 204, nil)
	call("GET", "/api/v1/workflows/00000000-0000-0000-0000-000000000000/activation", nil, 404, nil)

	// Retention removes old events (keeping executions) but not recent ones.
	p.Exec(ctx, `UPDATE normalized_events SET received_at = now() - interval '100 days' WHERE id = (SELECT id FROM normalized_events ORDER BY received_at LIMIT 1)`)
	retention := &schedule.RetentionWorker{Pool: p, Events: 90 * 24 * time.Hour}
	if err := retention.Work(ctx, &river.Job[schedule.RetentionArgs]{}); err != nil {
		t.Fatal(err)
	}
	if scalar(`SELECT count(*) FROM normalized_events`) != 2 || scalar(`SELECT count(*) FROM workflow_executions WHERE workflow_id = $1`, w.ID) != 3 ||
		scalar(`SELECT count(*) FROM workflow_executions WHERE event_id IS NULL AND workflow_id = $1`, w.ID) != 1 {
		t.Fatal("retention removed the wrong rows")
	}

	// The list shows the dashboard fields: next scheduled run and 24-hour counts.
	call("PUT", "/api/v1/workflows/"+w.ID+"/activation", map[string]any{"version": 1}, 200, nil)
	p.Exec(ctx, `UPDATE workflow_executions SET status = 'failed' WHERE id = (SELECT id FROM workflow_executions WHERE workflow_id = $1 ORDER BY created_at LIMIT 1)`, w.ID)
	var page workflow.WorkflowPage
	call("GET", "/api/v1/workflows", nil, 200, &page)
	for _, item := range page.Items {
		// The inactive polling workflow still reports its trigger type.
		if item.ID == polled.ID && (item.Active || item.StartType != "jira.trigger" || item.Schedule != nil) {
			t.Fatalf("unexpected inactive entry %+v", item)
		}
	}
	var listed *workflow.Workflow
	for i := range page.Items {
		if page.Items[i].ID == w.ID {
			listed = &page.Items[i]
		}
	}
	if listed == nil || listed.NextRunAt == nil || !listed.NextRunAt.After(time.Now()) || listed.Runs24h != 3 || listed.Failed24h != 1 ||
		listed.StartType != "core.schedule" || listed.Schedule == nil || listed.Schedule.Cron != "*/5 * * * *" || listed.Schedule.TimeZone != "Asia/Seoul" {
		t.Fatalf("unexpected list entry %+v", listed)
	}

	// Deleting a workflow stops its trigger and removes its versions and history.
	call("DELETE", "/api/v1/workflows/"+w.ID, nil, 204, nil)
	call("GET", "/api/v1/workflows/"+w.ID, nil, 404, nil)
	call("DELETE", "/api/v1/workflows/"+w.ID, nil, 404, nil)
	call("DELETE", "/api/v1/workflows/not-a-uuid", nil, 404, nil)
	for _, table := range []string{"schedule_subscriptions", "workflow_executions", "workflow_versions", "workflow_drafts", "workflows"} {
		if n := scalar(`SELECT count(*) FROM `+table+` WHERE `+map[bool]string{true: "id", false: "workflow_id"}[table == "workflows"]+` = $1`, w.ID); n != 0 {
			t.Fatalf("%s still holds %d rows of the deleted workflow", table, n)
		}
	}
	if scalar(`SELECT count(*) FROM workflow_node_executions n WHERE NOT EXISTS (SELECT 1 FROM workflow_executions e WHERE e.id = n.execution_id)`) != 0 {
		t.Fatal("orphaned node executions")
	}
	if scalar(`SELECT count(*) FROM audit_logs WHERE action = 'workflow.deleted' AND resource_id = $1`, w.ID) != 1 {
		t.Fatal("deletion was not audited")
	}
	if scalar(`SELECT count(*) FROM normalized_events`) != 2 || scalar(`SELECT count(*) FROM workflows WHERE id = $1`, polled.ID) != 1 {
		t.Fatal("deletion removed unrelated rows")
	}
	if n, _ := engine.RunDue(ctx, inserter); n != 0 {
		t.Fatalf("a deleted schedule started %d runs", n)
	}
}
