package tests

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// TestWorkflowDeletion covers who may delete a workflow with its records (ADR 0032).
func TestWorkflowDeletion(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := p.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	text := func(sql string, args ...any) (value string) {
		t.Helper()
		if err := p.QueryRow(ctx, sql, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	store := auth.NewStore(p)
	password := rand.Text()
	ids, sessions := map[string]string{}, map[string]string{}
	var workspace string
	for _, who := range []struct{ name, role string }{{"admin", "Administrator"}, {"editor", "Editor"}, {"operator", "Operator"}, {"outsider", ""}} {
		email := who.name + "@example.test"
		if err := store.CreateAccount(ctx, email, password, who.name, "UTC"); err != nil {
			t.Fatal(err)
		}
		ids[who.name] = text(`SELECT id::text FROM users WHERE email = $1`, email)
		if who.name == "admin" {
			workspace = text(`SELECT workspace_id::text FROM workspace_members WHERE user_id = $1`, ids["admin"])
		}
		if who.role != "" {
			exec(`UPDATE workspace_members SET workspace_id = $1, role = $2 WHERE user_id = $3`, workspace, who.role, ids[who.name])
		}
		var err error
		if sessions[who.name], err = store.Login(ctx, email, password); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, nil), nil))
	defer srv.Close()
	remove := func(who, id string) (int, string) {
		req, _ := http.NewRequestWithContext(ctx, "DELETE", srv.URL+"/api/v1/workflows/"+id, nil)
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: sessions[who]})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	expect := func(who, id string, want int, code string) {
		t.Helper()
		if got, body := remove(who, id); got != want || !strings.Contains(body, code) {
			t.Fatalf("%s: got %d %s, want %d %s", who, got, body, want, code)
		}
	}
	const refusal = `"administrator_required_to_delete"`

	version := func(flow string, number int, typ string) {
		t.Helper()
		exec(`INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, published_by) VALUES ($1, $2, $3, $4, $5)`, workspace, flow, number,
			`{"schemaVersion": 1, "nodes": [{"id": "start", "type": "core.trigger", "config": {}}, {"id": "note", "type": "http.request", "config": {}}, {"id": "step", "type": "`+typ+`", "config": {}}], "edges": []}`, ids["admin"])
		exec(`UPDATE workflows SET latest_version = $2 WHERE id = $1`, flow, number)
	}
	flow := func(typ string) string {
		t.Helper()
		id := text(`INSERT INTO workflows (workspace_id, name) VALUES ($1, 'Deploy') RETURNING id::text`, workspace)
		version(id, 1, typ)
		return id
	}
	job := 0
	const insertRun = `INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, status)
		VALUES (gen_random_uuid(), $1, $2, 1, $3, $4, '{}', $5) RETURNING id::text`
	// run stores a run of version 1 that reached the given action steps.
	run := func(flow, status string, reached ...string) {
		t.Helper()
		job++
		id := text(insertRun, workspace, flow, ids["admin"], job, status)
		for i, node := range reached {
			exec(`INSERT INTO workflow_action_attempts (execution_id, position, node_id, idempotency_key, request) VALUES ($1, $2, $3, gen_random_uuid()::text, '{}')`, id, i+1, node)
		}
	}

	t.Run("records", func(t *testing.T) {
		// A type that this server no longer registers counts as well.
		for _, typ := range []string{"core.approval", "agent.run", "retired.step"} {
			id := flow(typ)
			run(id, "succeeded", "note", "step")
			// Removing the step from the latest version does not help.
			version(id, 2, "core.transform")
			exec(`INSERT INTO schedule_subscriptions (workspace_id, workflow_id, version, node_id, cron, time_zone, next_run_at, activated_by) VALUES ($1, $2, 1, 'start', '0 0 * * *', 'UTC', now() + interval '1 day', $3)`, workspace, id, ids["admin"])
			expect("editor", id, 403, refusal)
			expect("operator", id, 403, `"permission_denied"`)
			expect("outsider", id, 404, `"workflow_not_found"`)
			if left := text(`SELECT concat_ws(' ', (SELECT count(*) FROM schedule_subscriptions WHERE workflow_id = $1), (SELECT count(*) FROM workflow_versions WHERE workflow_id = $1),
				(SELECT count(*) FROM workflow_action_attempts a JOIN workflow_executions x ON x.id = a.execution_id WHERE x.workflow_id = $1),
				(SELECT count(*) FROM audit_logs WHERE resource_id = $1))`, id); left != "1 2 2 0" {
				t.Fatalf("%s: a refused deletion left %s", typ, left)
			}
			expect("admin", id, 204, "")
			if entry := text(`SELECT concat_ws(' ', actor_id, detail->>'name') FROM audit_logs WHERE action = 'workflow.deleted' AND resource_id = $1`, id); entry != ids["admin"]+" Deploy" {
				t.Fatal(entry)
			}
		}
	})

	t.Run("no records", func(t *testing.T) {
		// Never run, ended before the step, and only other actions.
		unused := flow("core.approval")
		skipped := flow("agent.run")
		run(skipped, "failed", "note")
		ordinary := flow("http.request")
		run(ordinary, "succeeded", "note", "step")
		run(ordinary, "running", "note")
		for _, id := range []string{unused, skipped, ordinary} {
			expect("editor", id, 204, "")
		}
	})

	t.Run("unfinished runs", func(t *testing.T) {
		for _, status := range []string{"queued", "running"} {
			id := flow("agent.run")
			run(id, status)
			expect("editor", id, 403, refusal)
		}
	})

	t.Run("a run that starts during the deletion", func(t *testing.T) {
		id := flow("agent.run")
		tx, err := p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		job++
		if _, err := tx.Exec(ctx, insertRun, workspace, id, ids["admin"], job, "queued"); err != nil {
			t.Fatal(err)
		}
		type answer struct {
			code int
			body string
		}
		done := make(chan answer, 1)
		go func() {
			code, body := remove("editor", id)
			done <- answer{code, body}
		}()
		for text(`SELECT count(*)::text FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`) == "0" {
			select {
			case got := <-done:
				t.Fatalf("the deletion did not wait for the run: %+v", got)
			case <-time.After(20 * time.Millisecond):
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got.code != 403 || !strings.Contains(got.body, refusal) {
			t.Fatalf("%+v", got)
		}
	})
}
