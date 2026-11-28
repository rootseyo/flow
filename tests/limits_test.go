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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/BrightNetworks-kr/B-Flow/web"
	"github.com/jackc/pgx/v5/pgtype"
)

// TestUsageLimits covers the per-workspace limits of ADR 0017: connections,
// active workflows and monthly executions from manual runs, schedules and
// routed events, including concurrent requests for the last free slot.
func TestUsageLimits(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	limits := quota.Limits{Connections: 2, ActiveWorkflows: 1, MonthlyExecutions: 3}
	var rawKey [32]byte
	rand.Read(rawKey[:])
	key, _ := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	connections := connection.New(p, key, jira.NewClient(http.DefaultTransport))
	connections.Limits = limits
	opts := polling.DefaultOptions()
	opts.Limits = limits
	engine := polling.New(p, connections, opts)
	inserter, _ := queue.Inserter(p)
	store := auth.NewStore(p)
	password := rand.Text()
	for _, email := range []string{"limits@example.test", "other@example.test"} {
		if err := store.CreateAccount(ctx, email, password, "Limits "+email, "Asia/Seoul"); err != nil {
			t.Fatal(err)
		}
	}
	session, _ := store.Login(ctx, "limits@example.test", password)
	other, _ := store.Login(ctx, "other@example.test", password)
	workflows := workflow.New(p, inserter)
	workflows.Limits = limits
	manager := polling.NewManager(p, engine, inserter)
	manager.Limits = limits
	srv := httptest.NewServer(server.New(store, web.Assets(), false, connections, workflows, manager, server.WithLimits(limits)))
	defer srv.Close()
	call := func(cookie, method, path string, body any, want int, out any) string {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			reader = bytes.NewReader(data)
		}
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, reader)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: cookie})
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
	usage := func(cookie string) quota.Usage {
		t.Helper()
		var u quota.Usage
		call(cookie, "GET", "/api/v1/workspace/usage", nil, 200, &u)
		return u
	}

	// Connections: concurrent requests for the last slots create exactly the limit.
	connectionInput := func(name string) map[string]any {
		return map[string]any{"name": name, "authType": "oauth_client_credentials", "cloudId": mockCloud, "clientId": mockClientID, "clientSecret": mockSecret}
	}
	var wg sync.WaitGroup
	codes := make(chan int, 4)
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, _ := json.Marshal(connectionInput("Jira " + string(rune('A'+i))))
			req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/api/v1/connections", bytes.NewReader(data))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: session})
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			codes <- res.StatusCode
		}()
	}
	wg.Wait()
	close(codes)
	created, refused := 0, 0
	for code := range codes {
		switch code {
		case 201:
			created++
		case 403:
			refused++
		default:
			t.Fatalf("unexpected status %d", code)
		}
	}
	if created != 2 || refused != 2 {
		t.Fatalf("concurrent connections: %d created, %d refused", created, refused)
	}
	if body := call(session, "POST", "/api/v1/connections", connectionInput("Jira Z"), 403, nil); !strings.Contains(body, quota.ConnectionLimit) {
		t.Fatalf("connection limit: %s", body)
	}
	// Updating an existing connection is not a new connection; other workspaces are unaffected.
	var page connection.Page
	call(session, "GET", "/api/v1/connections", nil, 200, &page)
	first := page.Items[0]
	update := connectionInput("Renamed")
	update["revision"] = first.Revision
	delete(update, "clientSecret")
	call(session, "PUT", "/api/v1/connections/"+first.ID, update, 200, nil)
	call(other, "POST", "/api/v1/connections", connectionInput("Theirs"), 201, nil)

	// Active workflows: a second activation is refused, re-activation is not,
	// and deactivating frees the slot.
	definition := func(cron string) json.RawMessage {
		return json.RawMessage(`{"schemaVersion":1,"nodes":[{"id":"tick","type":"core.schedule","config":{"cron":"` + cron + `"}}],"edges":[]}`)
	}
	var a, b workflow.Workflow
	call(session, "POST", "/api/v1/workflows", map[string]any{"name": "A", "definition": definition("*/5 * * * *")}, 201, &a)
	call(session, "POST", "/api/v1/workflows", map[string]any{"name": "B", "definition": definition("*/10 * * * *")}, 201, &b)
	call(session, "PUT", "/api/v1/workflows/"+a.ID+"/activation", map[string]any{"version": 1}, 200, nil)
	if body := call(session, "PUT", "/api/v1/workflows/"+b.ID+"/activation", map[string]any{"version": 1}, 403, nil); !strings.Contains(body, quota.ActivationLimit) {
		t.Fatalf("activation limit: %s", body)
	}
	call(session, "PUT", "/api/v1/workflows/"+a.ID+"/activation", map[string]any{"version": 1}, 200, nil)
	if u := usage(session); u.ActiveWorkflows != 1 || u.Connections != 2 || u.Limits != limits {
		t.Fatalf("usage after activation: %+v", u)
	}
	call(session, "DELETE", "/api/v1/workflows/"+a.ID+"/activation", nil, 204, nil)
	call(session, "PUT", "/api/v1/workflows/"+b.ID+"/activation", map[string]any{"version": 1}, 200, nil)
	call(session, "DELETE", "/api/v1/workflows/"+b.ID+"/activation", nil, 204, nil)
	call(session, "PUT", "/api/v1/workflows/"+a.ID+"/activation", map[string]any{"version": 1}, 200, nil)

	// Monthly executions: one manual run, one schedule tick and one routed
	// event fill the limit; the next tick and event are recorded as suppressed
	// and the next manual run is refused.
	call(session, "POST", "/api/v1/workflows/"+a.ID+"/versions/1/executions", map[string]any{}, 202, nil)
	ticks := schedule.New(p, limits)
	p.Exec(ctx, `UPDATE schedule_subscriptions SET next_run_at = now() - interval '1 second'`)
	if n, err := ticks.RunDue(ctx, inserter); err != nil || n != 1 {
		t.Fatalf("first tick: %d %v", n, err)
	}
	var workspace, user string
	if err := p.QueryRow(ctx, `SELECT w.workspace_id, u.id FROM workflows w, users u WHERE w.id = $1 AND u.email = 'limits@example.test'`, a.ID).Scan(&workspace, &user); err != nil {
		t.Fatal(err)
	}
	route := func(resource string) {
		t.Helper()
		tx, err := p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var eventID string
		if err := tx.QueryRow(ctx, `INSERT INTO normalized_events (workspace_id, connector, source, type, resource_id, resource_key, occurred_at, deduplication_key, payload, changes)
			VALUES ($1, 'jira', 'polling', 'issue.created', $2, $2, now(), $2, '{}', '[]') RETURNING id`, workspace, resource).Scan(&eventID); err != nil {
			t.Fatal(err)
		}
		subscription := []dbsql.PollingSubscription{{WorkflowID: a.ID, WorkspaceID: workspace, Version: 1, EventTypes: []string{"issue.created"},
			Fields: []string{}, StartsAt: pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true}, ActivatedBy: user}}
		event := connector.Event{ID: eventID, WorkspaceID: workspace, Type: "issue.created", ResourceID: resource, ResourceKey: resource,
			OccurredAt: time.Now(), Payload: json.RawMessage(`{}`), Changes: []connector.Change{}}
		if err := engine.Route(ctx, inserter, tx, event, "external", subscription); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	route("EV-1")
	if u := usage(session); u.MonthlyExecutions != 3 {
		t.Fatalf("usage at the limit: %+v", u)
	}
	route("EV-2")
	p.Exec(ctx, `UPDATE schedule_subscriptions SET next_run_at = now() - interval '1 second'`)
	if n, err := ticks.RunDue(ctx, inserter); err != nil || n != 0 {
		t.Fatalf("tick over the limit: %d %v", n, err)
	}
	if body := call(session, "POST", "/api/v1/workflows/"+a.ID+"/versions/1/executions", map[string]any{}, 403, nil); !strings.Contains(body, quota.ExecutionLimit) {
		t.Fatalf("execution limit: %s", body)
	}
	var executions, suppressed int
	p.QueryRow(ctx, `SELECT count(*) FROM workflow_executions WHERE workspace_id = $1`, workspace).Scan(&executions)
	p.QueryRow(ctx, `SELECT count(*) FROM event_deliveries WHERE suppressed = 'execution_limit'`).Scan(&suppressed)
	if executions != 3 || suppressed != 2 {
		t.Fatalf("executions %d, suppressed deliveries %d", executions, suppressed)
	}
	// The suppressed tick advanced the schedule instead of retrying.
	var due int
	p.QueryRow(ctx, `SELECT count(*) FROM schedule_subscriptions WHERE next_run_at <= now()`).Scan(&due)
	if due != 0 {
		t.Fatal("suppressed tick left the schedule due")
	}
	// A new month starts from zero; other workspaces have their own counter.
	call(other, "GET", "/api/v1/workspace/usage", nil, 200, nil)
	p.Exec(ctx, `UPDATE workspace_usage SET period = period - interval '1 month' WHERE workspace_id = $1`, workspace)
	call(session, "POST", "/api/v1/workflows/"+a.ID+"/versions/1/executions", map[string]any{}, 202, nil)
	if u := usage(session); u.MonthlyExecutions != 1 {
		t.Fatalf("usage in a new month: %+v", u)
	}
	// Rolling back removes the counters and the new suppression reason; re-applying works.
	if err := database.MigrateTo(ctx, p, 11); err != nil {
		t.Fatal(err)
	}
	p.QueryRow(ctx, `SELECT count(*) FROM event_deliveries WHERE suppressed <> ''`).Scan(&suppressed)
	if suppressed != 0 {
		t.Fatalf("rollback kept %d suppressed deliveries", suppressed)
	}
	if err := database.MigrateTo(ctx, p, 12); err != nil {
		t.Fatal(err)
	}
}
