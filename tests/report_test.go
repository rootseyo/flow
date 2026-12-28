package tests

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/report"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// TestReport covers the approval and execution report (ADR 0031) on stored
// history. TestApprovals exports a decision made through the workflow engine.
func TestReport(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(p)
	password := rand.Text()
	ids, sessions := map[string]string{}, map[string]string{}
	names := []string{"admin", "lead", "gone", "outsider"}
	for _, name := range names {
		if err := store.CreateAccount(ctx, name+"@example.test", password, name, "Asia/Seoul"); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := p.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, name+"@example.test").Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := p.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	workspaceOf := func(who string) (id string) {
		t.Helper()
		if err := p.QueryRow(ctx, `SELECT workspace_id FROM workspace_members WHERE user_id = $1`, ids[who]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	workspace, other := workspaceOf("admin"), workspaceOf("outsider")
	exec(`UPDATE workspace_members SET workspace_id = $1, role = 'Editor' WHERE user_id = $2`, workspace, ids["lead"])
	for _, name := range names {
		var err error
		if sessions[name], err = store.Login(ctx, name+"@example.test", password); err != nil {
			t.Fatal(err)
		}
	}
	// What account deletion leaves behind (ADR 0019).
	exec(`UPDATE users SET email = 'deleted-' || id::text || '@deleted.invalid', name = '', deleted_at = now(), disabled_at = now() WHERE id = $1`, ids["gone"])

	const definition = `{"schemaVersion": 1, "nodes": [{"id": "start", "type": "core.trigger", "config": {}},
	  {"id": "ask", "type": "core.approval", "config": {"title": "x"}},
	  {"id": "run", "type": "agent.run", "config": {"label": "servers", "task": "restart"}},
	  {"id": "note", "type": "jira.addComment", "config": {}}], "edges": []}`
	flow := func(workspace, owner, name string) (id string) {
		t.Helper()
		if err := p.QueryRow(ctx, `INSERT INTO workflows (workspace_id, name) VALUES ($1, $2) RETURNING id`, workspace, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, published_by) VALUES ($1, $2, 1, $3, $4)`, workspace, id, definition, owner)
		return id
	}
	job := 0
	run := func(workspace, workflow, by, kind, status, created string) (id string) {
		t.Helper()
		job++
		if err := p.QueryRow(ctx, `INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, status, trigger_kind, created_at)
			VALUES (gen_random_uuid(), $1, $2, 1, $3, $4, '{}', $5, $6, $7) RETURNING id`, workspace, workflow, by, job, status, kind, created).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	step := func(execution, node string, position int) {
		t.Helper()
		exec(`INSERT INTO workflow_action_attempts (execution_id, position, node_id, idempotency_key, request, created_at)
			VALUES ($1::uuid, $2, $3, gen_random_uuid()::text, '{"secret": "do-not-export"}', '2026-12-10T01:00:00Z')`, execution, position, node)
	}
	done := func(execution, node string, position int, status, branch, code, output string) {
		t.Helper()
		exec(`INSERT INTO workflow_node_executions (execution_id, position, node_id, status, branch, error_code, output, finished_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, '2026-12-10T02:00:00Z')`, execution, position, node, status, branch, code, output)
	}
	ask := func(workspace, execution, title, state string, by any) {
		t.Helper()
		exec(`INSERT INTO workflow_approvals (workspace_id, execution_id, node_id, title, message, allow_requester, state, expires_at, decided_by, decided_at, comment)
			VALUES ($1, $2, 'ask', $3, 'Line 1
Line "2", end', false, $4, '2026-12-13T00:00:00Z', $5::uuid, CASE WHEN $5::uuid IS NULL THEN NULL ELSE '2026-12-10T01:30:00Z'::timestamptz END,
			CASE WHEN $5::uuid IS NULL THEN '' ELSE '+1 fine' END)`, workspace, execution, title, state, by)
	}
	deploy := flow(workspace, ids["admin"], "=HYPERLINK(1)")

	// Approved, then run on the agent that took the labelled task, then a Jira write.
	full := run(workspace, deploy, ids["lead"], "manual", "succeeded", "2026-12-10T00:00:00Z")
	step(full, "ask", 1)
	ask(workspace, full, "Deploy", "approved", ids["admin"])
	done(full, "ask", 1, "succeeded", "approved", "", `{"decision": "approved"}`)
	step(full, "run", 2)
	exec(`INSERT INTO agent_jobs (workspace_id, execution_id, node_id, agent, label, task, result) VALUES ($1, $2, 'run', 'web-1', 'servers', 'restart', 0)`, workspace, full)
	done(full, "run", 2, "succeeded", "", "", `{"output": "do-not-export", "exitCode": 0}`)
	step(full, "note", 3)
	done(full, "note", 3, "succeeded", "", "", `{}`)
	// People who left, and a handled agent failure without its job.
	left := run(workspace, deploy, ids["gone"], "manual", "succeeded", "2026-12-11T00:00:00Z")
	step(left, "ask", 1)
	ask(workspace, left, "Old", "rejected", ids["gone"])
	step(left, "run", 2)
	done(left, "run", 2, "failed", "error", "agent_task_failed", `{"error": "agent_task_failed", "detail": {"exitCode": -3, "output": ""}}`)
	// An event whose record is gone, a run that ended while waiting, one that waits, and one that broke off.
	event := run(workspace, deploy, ids["admin"], "event", "failed", "2026-12-12T00:00:00Z")
	step(event, "ask", 1)
	ask(workspace, event, "Ended", "open", nil)
	var eventID string
	if err := p.QueryRow(ctx, `INSERT INTO normalized_events (workspace_id, connector, source, type, resource_key, occurred_at, deduplication_key, payload)
		VALUES ($1, 'jira', 'polling', 'issue.created', 'OPS-7', now(), 'k', '{}') RETURNING id`, workspace).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	waiting := run(workspace, deploy, ids["admin"], "event", "running", "2026-12-13T00:00:00Z")
	exec(`UPDATE workflow_executions SET event_id = $1 WHERE id = $2`, eventID, waiting)
	step(waiting, "ask", 1)
	ask(workspace, waiting, "Waiting", "open", nil)
	broken := run(workspace, deploy, ids["admin"], "manual", "failed", "2026-12-14T00:00:00Z")
	step(broken, "run", 1)
	// Not in the report: no action step, another workspace.
	run(workspace, deploy, ids["admin"], "manual", "succeeded", "2026-12-15T00:00:00Z")
	foreign := run(other, flow(other, ids["outsider"], "Foreign"), ids["outsider"], "manual", "succeeded", "2026-12-15T00:00:00Z")
	step(foreign, "ask", 1)
	ask(other, foreign, "Foreign", "approved", ids["outsider"])
	// The first and last second of 20 December in Seoul, and their neighbours.
	for _, at := range []string{"2026-12-19T14:59:59Z", "2026-12-19T15:00:00Z", "2026-12-20T14:59:59Z", "2026-12-20T15:00:00Z"} {
		step(run(workspace, deploy, ids["admin"], "manual", "failed", at), "run", 1)
	}

	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, nil, nil))
	defer srv.Close()
	get := func(who, query string, want int) (string, http.Header) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/v1/reports/approvals?"+query, nil)
		if who != "" {
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: sessions[who]})
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d: %s %v", who, query, res.StatusCode, want, data, err)
		}
		return string(data), res.Header
	}
	parse := func(data string) [][]string {
		t.Helper()
		rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(data, "\ufeff"))).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	const december = "from=2026-12-01&to=2026-12-18"
	get("", december, 401)
	get("lead", december, 403)
	for _, bad := range []string{"", "from=2026-12-02&to=2026-12-01", "from=2025-01-01&to=2026-12-31", "from=x&to=2026-12-01"} {
		if body, _ := get("admin", bad, 422); !strings.Contains(body, "invalid_report_period") {
			t.Fatal(body)
		}
	}

	data, header := get("admin", december, 200)
	if !strings.HasPrefix(data, "\ufeff") || header.Get("Content-Type") != "text/csv; charset=utf-8" ||
		header.Get("Content-Disposition") != `attachment; filename="brightflow-report-2026-12-01-2026-12-18.csv"` {
		t.Fatalf("%v", header)
	}
	if strings.Contains(data, "do-not-export") || strings.Contains(data, "Foreign") || strings.Contains(data, "deleted.invalid") {
		t.Fatal("the report holds data that does not belong in it")
	}
	const message = "Line 1\nLine \"2\", end"
	const requested, finished, decided = "2026-12-10 10:00:00 +09:00", "2026-12-10 11:00:00 +09:00", "2026-12-10 10:30:00 +09:00"
	at := func(day string) string { return "2026-12-" + day + " 09:00:00 +09:00" }
	want := [][]string{
		{at("10"), "'=HYPERLINK(1)", "1", "lead@example.test", "Succeeded", "ask", "Approval", "Deploy", message, "", requested, "Approved", "admin@example.test", decided, "'+1 fine", "", "", full},
		{at("10"), "'=HYPERLINK(1)", "1", "lead@example.test", "Succeeded", "run", "Agent task", "restart", "", "web-1", requested, "Succeeded", "", finished, "", "", "0", full},
		{at("10"), "'=HYPERLINK(1)", "1", "lead@example.test", "Succeeded", "note", "jira.addComment", "", "", "", requested, "Succeeded", "", finished, "", "", "", full},
		{at("11"), "'=HYPERLINK(1)", "1", "Deleted account", "Succeeded", "ask", "Approval", "Old", message, "", requested, "Rejected", "Deleted account", decided, "'+1 fine", "", "", left},
		{at("11"), "'=HYPERLINK(1)", "1", "Deleted account", "Succeeded", "run", "Agent task", "restart", "", "servers", requested, "Failed", "", finished, "", "agent_task_failed", "-3", left},
		{at("12"), "'=HYPERLINK(1)", "1", "Event (removed by retention)", "Failed", "ask", "Approval", "Ended", message, "", requested, "Run ended without a decision", "", "", "", "", "", event},
		{at("13"), "'=HYPERLINK(1)", "1", "jira OPS-7", "Running", "ask", "Approval", "Waiting", message, "", requested, "Waiting for a decision", "", "", "", "", "", waiting},
		{at("14"), "'=HYPERLINK(1)", "1", "admin@example.test", "Failed", "run", "Agent task", "restart", "", "servers", requested, "Interrupted", "", "", "", "", "", broken},
	}
	rows := parse(data)
	if len(rows) != len(want)+1 {
		t.Fatalf("%d rows: %s", len(rows), data)
	}
	for i, row := range want {
		if !slices.Equal(rows[i+1], row) {
			t.Errorf("row %d:\n got %q\nwant %q", i+1, rows[i+1], row)
		}
	}
	korean, _ := get("admin", december+"&lang=ko", 200)
	if rows := parse(korean); rows[0][0] != "실행 시작" || rows[1][11] != "승인" || rows[4][3] != "삭제된 계정" || rows[4][12] != "삭제된 계정" || len(rows) != len(want)+1 {
		t.Fatalf("%q", rows)
	}
	// Whole days in the workspace's time zone, both ends included.
	data, _ = get("admin", "from=2026-12-20&to=2026-12-20", 200)
	if rows := parse(data); len(rows) != 3 || rows[1][0] != "2026-12-20 00:00:00 +09:00" || rows[2][0] != "2026-12-20 23:59:59 +09:00" {
		t.Fatalf("%q", rows)
	}
	// An empty period is a file with headers only.
	data, _ = get("admin", "from=2020-01-01&to=2020-01-31", 200)
	if rows := parse(data); len(rows) != 1 {
		t.Fatalf("%q", rows)
	}
	var audited int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'report.exported' AND actor_id = $1 AND workspace_id = $2 AND detail = '{"from": "2026-12-01", "to": "2026-12-18"}'`,
		ids["admin"], workspace).Scan(&audited); err != nil || audited != 2 {
		t.Fatalf("%d audit entries, %v", audited, err)
	}

	// Small batches give the same report: no row is lost or repeated between them.
	period, err := report.ParsePeriod("2026-12-01", "2026-12-31", "Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	var whole string
	for _, batch := range []int32{1000, 1, 2, 3, 12} {
		service := report.New(p)
		service.Batch = batch
		var out strings.Builder
		if err := service.Write(ctx, &out, workspace, period, "en"); err != nil {
			t.Fatal(err)
		}
		if whole == "" {
			whole = out.String()
			if n := len(parse(whole)); n != 13 {
				t.Fatalf("%d rows", n)
			}
		}
		if out.String() != whole {
			t.Fatalf("batches of %d changed the report", batch)
		}
	}
	// A writer that fails after the first bytes is an error, never a short success.
	if err := report.New(p).Write(ctx, &failingWriter{left: 1}, workspace, period, "en"); err == nil {
		t.Fatal("a cut report was reported as complete")
	}
}

type failingWriter struct{ left int }

func (w *failingWriter) Write(data []byte) (int, error) {
	if w.left--; w.left < 0 {
		return 0, io.ErrClosedPipe
	}
	return len(data), nil
}
