package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/accounts"
	"github.com/BrightNetworks-kr/B-Flow/internal/approvals"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
)

// TestApprovals covers approval steps (ADR 0029).
func TestApprovals(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	inserter, err := queue.Inserter(p)
	if err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(p)
	sessions, ids := map[string]string{}, map[string]string{}
	password := rand.Text()
	account := func(name string) {
		t.Helper()
		email := name + "@example.test"
		if err := store.CreateAccount(ctx, email, password, name, "Asia/Seoul"); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := p.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	for _, name := range []string{"admin", "lead", "viewer", "outsider"} {
		account(name)
	}
	var workspace string
	if err := p.QueryRow(ctx, `SELECT workspace_id FROM workspace_members WHERE user_id = $1`, ids["admin"]).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	// The lead approves without being allowed to edit or run workflows.
	for _, name := range []string{"lead", "viewer"} {
		if _, err := p.Exec(ctx, `UPDATE workspace_members SET workspace_id = $1, role = 'Viewer' WHERE user_id = $2`, workspace, ids[name]); err != nil {
			t.Fatal(err)
		}
	}
	for name := range ids {
		if sessions[name], err = store.Login(ctx, name+"@example.test", password); err != nil {
			t.Fatal(err)
		}
	}

	mailer := &recordingMailer{}
	start := func() *river.Client[pgx.Tx] {
		t.Helper()
		worker, err := queue.New(p, queue.Config{Workers: 4, Workflows: true, RetryPolicy: fastRetry{},
			ApprovalMail: approvals.MailWorker{Mailer: mailer, PublicURL: "https://app.example.test"}})
		if err != nil {
			t.Fatal(err)
		}
		service := approvals.New(p, worker)
		// Longer than the test, so that progress proves a decision wakes the job.
		service.Recheck = 10 * time.Minute
		integrations.ConfigureApprovals(service)
		if err := worker.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return worker
	}
	defer integrations.ConfigureApprovals(nil)
	worker := start()
	defer func() { stopWorker(t, worker) }()

	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), polling.NewManager(p, nil, inserter),
		server.WithApprovals(approvals.New(p, inserter)), server.WithAccounts(accounts.New(&accounts.Config{}, p, store, nil, nil))))
	defer srv.Close()
	request := func(who, method, path string, body any) (int, string) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			reader = bytes.NewReader(data)
		}
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, reader)
		req.Header.Set("Content-Type", "application/json")
		if who != "" {
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: sessions[who]})
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return 0, ""
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	call := func(who, method, path string, body any, want int, out any) string {
		t.Helper()
		code, data := request(who, method, path, body)
		if code != want {
			t.Fatalf("%s %s %s: got %d want %d: %s", who, method, path, code, want, data)
		}
		if out != nil {
			if err := json.Unmarshal([]byte(data), out); err != nil {
				t.Fatal(err)
			}
		}
		return data
	}
	flow := func(config, extra string) json.RawMessage {
		return json.RawMessage(`{"schemaVersion": 1, "nodes": [
		  {"id": "start", "type": "core.trigger", "config": {}},
		  {"id": "ask", "type": "core.approval", "config": ` + config + extra + `},
		  {"id": "yes", "type": "core.transform", "config": {"expression": "{'by': nodes.ask.decidedBy, 'why': nodes.ask.comment}"}},
		  {"id": "no", "type": "core.transform", "config": {"expression": "nodes.ask.decision"}},
		  {"id": "problem", "type": "core.transform", "config": {"expression": "nodes.ask.error"}}
		], "edges": [{"from": "start", "to": "ask"}, {"from": "ask", "to": "yes", "when": "approved"},
		  {"from": "ask", "to": "no", "when": "rejected"}, {"from": "ask", "to": "problem", "when": "error"}]}`)
	}
	const onError = `, "onError": "continue"`
	byLead := `{"title": "Deploy {{ input.app }}", "message": "Reason:\n{{ input.reason }}", "approvers": "members", "members": ["` + ids["lead"] + `"], "timeoutHours": 24}`
	create := func(definition json.RawMessage) workflow.Workflow {
		t.Helper()
		var w workflow.Workflow
		call("admin", "POST", "/api/v1/workflows", map[string]any{"name": "Deploy " + rand.Text()[:6], "definition": definition}, 201, &w)
		return w
	}
	input := map[string]any{"input": map[string]any{"app": "billing", "reason": "Fix <script>alert(1)</script>"}}
	run := func(w workflow.Workflow) string {
		t.Helper()
		var x executionView
		call("admin", "POST", "/api/v1/workflows/"+w.ID+"/versions/1/executions", input, 202, &x)
		return x.ID
	}
	list := func(who string) approvals.List {
		t.Helper()
		var l approvals.List
		call(who, "GET", "/api/v1/approvals", nil, 200, &l)
		return l
	}
	waitOpen := func(who, execution string) approvals.Open {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			for _, item := range list(who).Open {
				if item.ExecutionID == execution {
					return item
				}
			}
		}
		t.Fatal("no approval request appeared: " + call("admin", "GET", "/api/v1/executions/"+execution, nil, 200, nil))
		return approvals.Open{}
	}
	// parked waits until the job sleeps, so that a decision has to wake it.
	parked := func(execution string) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			var state string
			if err := p.QueryRow(ctx, `SELECT j.state::text FROM river_job j JOIN workflow_executions x ON x.job_id = j.id WHERE x.id = $1`, execution).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if state == "scheduled" {
				return
			}
		}
		t.Fatal("the job did not start waiting")
	}
	finish := func(execution string) executionView {
		t.Helper()
		var x executionView
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			call("admin", "GET", "/api/v1/executions/"+execution, nil, 200, &x)
			if x.Status == "succeeded" || x.Status == "failed" {
				return x
			}
		}
		t.Fatalf("the execution did not finish: %+v", x)
		return x
	}
	decide := func(who, id, decision, comment string) (int, string) {
		t.Helper()
		return request(who, "POST", "/api/v1/approvals/"+id+"/decision", map[string]string{"decision": decision, "comment": comment})
	}
	expect := func(who, id, decision, comment string, code int, message string) {
		t.Helper()
		if got, body := decide(who, id, decision, comment); got != code || !strings.Contains(body, message) {
			t.Fatalf("%s %s: got %d %s, want %d %s", who, decision, got, body, code, message)
		}
	}

	// Every edge must name a branch, and named approvers must exist in the form.
	loose := strings.Replace(string(flow(byLead, onError)), `"to": "yes", "when": "approved"`, `"to": "yes"`, 1)
	if body := call("admin", "POST", "/api/v1/workflows", map[string]any{"name": "Loose", "definition": json.RawMessage(loose)}, 422, nil); !strings.Contains(body, "must name a branch") {
		t.Fatal(body)
	}
	call("admin", "POST", "/api/v1/workflows", map[string]any{"name": "Nobody", "definition": flow(`{"title": "x", "approvers": "members", "members": []}`, onError)}, 422, nil)

	leadFlow := create(flow(byLead, onError))
	t.Run("approve", func(t *testing.T) {
		id := run(leadFlow)
		item := waitOpen("lead", id)
		parked(id)
		if !item.CanDecide || item.Title != "Deploy billing" || item.Message != "Reason:\nFix <script>alert(1)</script>" ||
			item.RequestedBy != "admin@example.test" || time.Until(item.ExpiresAt) < 23*time.Hour {
			t.Fatalf("unexpected request %+v", item)
		}
		if waitOpen("viewer", id).CanDecide || waitOpen("admin", id).CanDecide {
			t.Fatal("only the named approver may decide")
		}
		if len(list("outsider").Open) != 0 {
			t.Fatal("another workspace sees the request")
		}
		// The API shows what the run is waiting for, everywhere it is listed.
		for _, path := range []string{"/api/v1/executions/" + id, "/api/v1/executions", "/api/v1/workflows", "/api/v1/workflows/" + leadFlow.ID + "/executions"} {
			if body := call("viewer", "GET", path, nil, 200, nil); !strings.Contains(body, `"waitingFor":"approval"`) {
				t.Fatalf("%s: %s", path, body)
			}
		}
		// Waiting for days is not a stalled run.
		if _, err := p.Exec(ctx, `UPDATE workflow_executions SET created_at = now() - interval '2 days' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		report, err := system.New(p, false).Health(ctx, workspace)
		if data, _ := json.Marshal(report); err != nil || !strings.Contains(string(data), `"stalled":0`) {
			t.Fatalf("%s %v", data, err)
		}
		expect("", item.ID, "approved", "", 401, "sign_in_required")
		expect("viewer", item.ID, "approved", "", 403, "approval_not_approver")
		expect("admin", item.ID, "approved", "", 403, "approval_not_approver")
		expect("outsider", item.ID, "approved", "", 404, "approval_not_found")
		expect("lead", item.ID, "maybe", "", 422, "invalid_approval_decision")
		expect("lead", item.ID, "rejected", "  ", 422, "approval_comment_required")
		expect("lead", item.ID, "approved", "Go ahead", 204, "")
		expect("lead", item.ID, "rejected", "Too late", 409, "approval_closed")
		x := finish(id)
		if x.Status != "succeeded" || x.statuses() != "start=succeeded ask=succeededapproved yes=succeeded no=skipped problem=skipped" ||
			x.output("yes") != `{"by":"`+ids["lead"]+`","why":"Go ahead"}` {
			t.Fatalf("%s %s", x.statuses(), x.output("yes"))
		}
		recent := list("viewer").Recent
		if len(recent) != 1 || recent[0].Decision != "approved" || recent[0].DecidedBy != "lead@example.test" || recent[0].Comment != "Go ahead" {
			t.Fatalf("unexpected history %+v", recent)
		}
		var audited int
		if err := p.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'approval.approved' AND actor_id = $1 AND detail->>'approval' = $2`, ids["lead"], item.ID).Scan(&audited); err != nil || audited != 1 {
			t.Fatalf("audit entries %d %v", audited, err)
		}
	})

	t.Run("reject", func(t *testing.T) {
		id := run(leadFlow)
		item := waitOpen("lead", id)
		parked(id)
		expect("lead", item.ID, "rejected", "Not this week", 204, "")
		if x := finish(id); x.statuses() != "start=succeeded ask=succeededrejected yes=skipped no=succeeded problem=skipped" || x.output("no") != `"rejected"` {
			t.Fatal(x.statuses())
		}
	})

	t.Run("expiry", func(t *testing.T) {
		stop := create(json.RawMessage(strings.Replace(string(flow(byLead, "")), `, {"from": "ask", "to": "problem", "when": "error"}`, `, {"from": "no", "to": "problem"}`, 1)))
		for _, c := range []struct {
			flow         workflow.Workflow
			status, last string
		}{{leadFlow, "succeeded", "problem=succeeded"}, {stop, "failed", "ask=failed"}} {
			id := run(c.flow)
			item := waitOpen("lead", id)
			parked(id)
			if _, err := p.Exec(ctx, `UPDATE workflow_approvals SET expires_at = now() WHERE id = $1`, item.ID); err != nil {
				t.Fatal(err)
			}
			expect("lead", item.ID, "approved", "", 409, "approval_closed")
			var job int64
			p.QueryRow(ctx, `SELECT job_id FROM workflow_executions WHERE id = $1`, id).Scan(&job)
			if _, err := inserter.JobRetry(ctx, job); err != nil {
				t.Fatal(err)
			}
			x := finish(id)
			if x.Status != c.status || !strings.HasSuffix(x.statuses(), c.last) || !strings.Contains(string(mustJSON(x)), "approval_expired") {
				t.Fatalf("%s %s", x.Status, x.statuses())
			}
		}
	})

	t.Run("one of many decisions wins", func(t *testing.T) {
		id := run(leadFlow)
		item := waitOpen("lead", id)
		parked(id)
		var wg sync.WaitGroup
		codes := make([]int, 8)
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i], _ = decide("lead", item.ID, []string{"approved", "rejected"}[i%2], "race")
			}()
		}
		wg.Wait()
		won := 0
		for _, code := range codes {
			if code == 204 {
				won++
			} else if code != 409 {
				t.Fatalf("unexpected answers %v", codes)
			}
		}
		var audited int
		p.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE detail->>'approval' = $1`, item.ID).Scan(&audited)
		if won != 1 || audited != 1 {
			t.Fatalf("%d winners, %d audit entries", won, audited)
		}
		finish(id)
	})

	t.Run("requester and approver rules", func(t *testing.T) {
		// The only Administrator started the run, so nobody is left to ask.
		x := finish(run(create(flow(`{"title": "Self", "approvers": "administrators"}`, onError))))
		if x.output("problem") != `"approval_no_approver"` {
			t.Fatalf("%s %s", x.statuses(), x.output("problem"))
		}
		// With a second approver the request exists, but the requester is refused.
		both := create(flow(`{"title": "Both", "approvers": "members", "members": ["`+ids["lead"]+`", "`+ids["admin"]+`"]}`, onError))
		id := run(both)
		item := waitOpen("admin", id)
		parked(id)
		if item.CanDecide {
			t.Fatal("the requester must not be offered a decision")
		}
		expect("admin", item.ID, "approved", "", 403, "approval_own_request")
		// A removed member cannot decide any more.
		if _, err := p.Exec(ctx, `DELETE FROM workspace_members WHERE user_id = $1`, ids["lead"]); err != nil {
			t.Fatal(err)
		}
		expect("lead", item.ID, "approved", "", 401, "sign_in_required")
		if _, err := p.Exec(ctx, `INSERT INTO workspace_members(workspace_id, user_id, role) VALUES ($1, $2, 'Viewer')`, workspace, ids["lead"]); err != nil {
			t.Fatal(err)
		}
		if sessions["lead"], err = store.Login(ctx, "lead@example.test", password); err != nil {
			t.Fatal(err)
		}
		expect("lead", item.ID, "approved", "", 204, "")
		finish(id)
		// The step may allow it.
		id = run(create(flow(`{"title": "Self", "approvers": "administrators", "allowRequester": true}`, onError)))
		item = waitOpen("admin", id)
		parked(id)
		expect("admin", item.ID, "approved", "", 204, "")
		finish(id)
	})

	t.Run("email", func(t *testing.T) {
		mailer.take()
		id := run(leadFlow)
		item := waitOpen("lead", id)
		var sent []sentMail
		for deadline := time.Now().Add(20 * time.Second); len(sent) == 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			sent = mailer.take()
		}
		if len(sent) != 1 || sent[0].to != "lead@example.test" || !strings.Contains(sent[0].subject, "Deploy billing") ||
			!strings.Contains(sent[0].body, "https://app.example.test/approvals") || strings.Contains(sent[0].body, "script") {
			t.Fatalf("unexpected mail %+v", sent)
		}
		parked(id)
		expect("lead", item.ID, "approved", "", 204, "")
		finish(id)
	})

	t.Run("only administrators change a flow with an approval", func(t *testing.T) {
		plain := json.RawMessage(`{"schemaVersion": 1, "nodes": [{"id": "start", "type": "core.trigger", "config": {}},
		  {"id": "deploy", "type": "core.transform", "config": {"expression": "'deployed'"}}], "edges": [{"from": "start", "to": "deploy"}]}`)
		scheduled := func(definition json.RawMessage) json.RawMessage {
			return json.RawMessage(strings.Replace(string(definition), `"core.trigger", "config": {}`, `"core.schedule", "config": {"cron": "0 9 * * *"}`, 1))
		}
		approved := flow(byLead, onError)
		setRole := func(who, role string) {
			t.Helper()
			if _, err := p.Exec(ctx, `UPDATE workspace_members SET role = $1 WHERE user_id = $2 AND workspace_id = $3`, role, ids[who], workspace); err != nil {
				t.Fatal(err)
			}
		}
		setRole("viewer", "Editor")
		setRole("lead", "Operator")
		defer func() { setRole("viewer", "Viewer"); setRole("lead", "Viewer") }()
		publish := func(who, id string, base int, definition json.RawMessage, want int) {
			t.Helper()
			body := call(who, "POST", "/api/v1/workflows/"+id+"/versions", map[string]any{"baseVersion": base, "definition": definition}, want, nil)
			if want == 403 && !strings.Contains(body, "administrator_required_for_approval") {
				t.Fatal(body)
			}
		}
		const editor = "viewer"
		var w workflow.Workflow
		call(editor, "POST", "/api/v1/workflows", map[string]any{"name": "Protected", "definition": scheduled(plain)}, 201, &w)
		path := "/api/v1/workflows/" + w.ID
		publish(editor, w.ID, 1, scheduled(plain), 201)
		// An editor may add the approval, but not remove, weaken or go around it.
		publish(editor, w.ID, 2, scheduled(approved), 201)
		weaker := strings.Replace(string(approved), `"timeoutHours": 24`, `"timeoutHours": 24, "allowRequester": true`, 1)
		around := strings.Replace(string(approved), `{"from": "start", "to": "ask"}`, `{"from": "start", "to": "ask"}, {"from": "start", "to": "yes"}`, 1)
		if weaker == string(approved) || around == string(approved) {
			t.Fatal("the fixture did not change")
		}
		for _, definition := range []json.RawMessage{plain, json.RawMessage(weaker), json.RawMessage(around)} {
			publish(editor, w.ID, 3, scheduled(definition), 403)
		}
		call(editor, "GET", path, nil, 200, &w)
		if w.LatestVersion != 3 {
			t.Fatalf("a refused publish left version %d", w.LatestVersion)
		}
		// Older versions lack the approval; the latest one stays usable.
		for _, who := range []string{editor, "lead"} {
			for _, body := range []string{
				call(who, "POST", path+"/versions/2/executions", input, 403, nil),
				call(who, "PUT", path+"/activation", map[string]any{"version": 2}, 403, nil),
			} {
				if !strings.Contains(body, "administrator_required_for_approval") {
					t.Fatal(body)
				}
			}
			call(who, "POST", path+"/versions/3/executions", input, 202, nil)
			call(who, "PUT", path+"/activation", map[string]any{"version": 3}, 200, nil)
		}
		call("admin", "POST", path+"/versions/2/executions", input, 202, nil)
		// A webhook that still runs an older version keeps its URL: a new one would
		// let its holder start the flow without the approval.
		hooked := func(definition json.RawMessage) json.RawMessage {
			return json.RawMessage(strings.Replace(string(definition), `"core.trigger"`, `"core.webhook"`, 1))
		}
		var hook workflow.Workflow
		call(editor, "POST", "/api/v1/workflows", map[string]any{"name": "Hooked", "definition": hooked(plain)}, 201, &hook)
		hookPath := "/api/v1/workflows/" + hook.ID
		call(editor, "PUT", hookPath+"/activation", map[string]any{"version": 1}, 200, nil)
		call(editor, "POST", hookPath+"/activation/webhook-token", nil, 200, nil)
		publish(editor, hook.ID, 1, hooked(approved), 201)
		for _, who := range []string{editor, "lead"} {
			if body := call(who, "POST", hookPath+"/activation/webhook-token", nil, 403, nil); !strings.Contains(body, "administrator_required_for_approval") {
				t.Fatal(body)
			}
		}
		call("admin", "POST", hookPath+"/activation/webhook-token", nil, 200, nil)
		call(editor, "PUT", hookPath+"/activation", map[string]any{"version": 2}, 200, nil)
		call(editor, "POST", hookPath+"/activation/webhook-token", nil, 200, nil)
		call("admin", "DELETE", hookPath, nil, 204, nil)
		// A run of the old version that meets an administrator's publish waits for
		// it and is then refused.
		var racing workflow.Workflow
		call(editor, "POST", "/api/v1/workflows", map[string]any{"name": "Racing", "definition": plain}, 201, &racing)
		tx, err := p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `UPDATE workflows SET latest_version = 2 WHERE id = $1`, racing.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, layout, published_by)
			SELECT workspace_id, workflow_id, 2, $2, layout, published_by FROM workflow_versions WHERE workflow_id = $1`, racing.ID, approved); err != nil {
			t.Fatal(err)
		}
		status := make(chan int, 1)
		go func() {
			req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/api/v1/workflows/"+racing.ID+"/versions/1/executions", bytes.NewReader(mustJSON(input)))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: sessions[editor]})
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				status <- 0
				return
			}
			res.Body.Close()
			status <- res.StatusCode
		}()
		select {
		case code := <-status:
			t.Fatalf("the run did not wait for the publish: %d", code)
		case <-time.After(time.Second):
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if code := <-status; code != 403 {
			t.Fatalf("the old version ran: %d", code)
		}
		call("admin", "DELETE", "/api/v1/workflows/"+racing.ID, nil, 204, nil)
		// The editor's draft survives a refused publish and an administrator publishes it.
		var draft workflow.Draft
		call(editor, "PUT", path+"/draft", map[string]any{"revision": 0, "baseVersion": 3, "definition": scheduled(plain)}, 200, &draft)
		input := map[string]any{"baseVersion": 3, "definition": scheduled(plain), "draftRevision": draft.Revision}
		call(editor, "POST", path+"/versions", input, 403, nil)
		call("admin", "GET", path+"/draft", nil, 200, &draft)
		if draft.Revision == 0 {
			t.Fatal("the refused publish removed the draft")
		}
		call("admin", "POST", path+"/versions", input, 201, nil)
		// Without an approval in the latest version, editors may publish again.
		publish(editor, w.ID, 4, scheduled(plain), 201)
		// Its open requests must not show up in the tests below.
		call("admin", "DELETE", path, nil, 204, nil)
	})

	if *browser {
		t.Run("browser", func(t *testing.T) {
			browserCtx, cancelBrowser := context.WithTimeout(ctx, 90*time.Second)
			defer cancelBrowser()
			cmd := exec.CommandContext(browserCtx, "npm", "run", "test:e2e", "--", "approvals.spec.ts")
			cmd.Dir = "../web"
			cmd.Env = append(os.Environ(), "BRIGHTFLOW_TEST_URL="+srv.URL, "BRIGHTFLOW_TEST_APPROVAL_PASSWORD="+password)
			if *browserChannel != "" {
				cmd.Env = append(cmd.Env, "BRIGHTFLOW_BROWSER_CHANNEL="+*browserChannel)
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("approval browser test: %v\n%s", err, out)
			}
			t.Log(string(out))
		})
	}

	t.Run("restart", func(t *testing.T) {
		id := run(leadFlow)
		item := waitOpen("lead", id)
		parked(id)
		stopWorker(t, worker)
		expect("lead", item.ID, "approved", "while stopped", 204, "")
		worker = start()
		if x := finish(id); x.statuses() != "start=succeeded ask=succeededapproved yes=succeeded no=skipped problem=skipped" {
			t.Fatal(x.statuses())
		}
		var requests int
		p.QueryRow(ctx, `SELECT count(*) FROM workflow_approvals WHERE execution_id = $1`, id).Scan(&requests)
		if requests != 1 {
			t.Fatalf("%d requests for one step", requests)
		}
	})

	// A decision stored while the job is running does not wake it; the next
	// check finds it. Many checks do not use up the step's attempts.
	t.Run("missed wake-up", func(t *testing.T) {
		service := approvals.New(p, worker)
		service.Recheck = time.Second
		integrations.ConfigureApprovals(service)
		id := run(leadFlow)
		item := waitOpen("lead", id)
		for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			var visits, waits int
			if err := p.QueryRow(ctx, `SELECT attempts, waits FROM workflow_action_attempts WHERE execution_id = $1`, id).Scan(&visits, &waits); err != nil {
				t.Fatal(err)
			}
			if waits > workflow.MaxActionAttempts+1 {
				if visits-waits > 1 {
					t.Fatalf("%d visits, %d waits", visits, waits)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("only %d checks", waits)
			}
		}
		if _, err := p.Exec(ctx, `UPDATE workflow_approvals SET state = 'approved', decided_by = $2, decided_at = now() WHERE id = $1`, item.ID, ids["lead"]); err != nil {
			t.Fatal(err)
		}
		if x := finish(id); x.Status != "succeeded" || !strings.Contains(x.statuses(), "ask=succeededapproved") {
			t.Fatal(x.statuses())
		}
	})

	// Errors spread over a long wait do not add up; each successful check clears them.
	t.Run("errors between checks", func(t *testing.T) {
		service := approvals.New(p, worker)
		service.Recheck = time.Second
		integrations.ConfigureApprovals(service)
		id := run(leadFlow)
		item := waitOpen("lead", id)
		// As if the step had failed four times in a row before its next check.
		if _, err := p.Exec(ctx, `UPDATE workflow_action_attempts SET attempts = attempts + $2 WHERE execution_id = $1`, id, workflow.MaxActionAttempts-1); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			var counted int
			if err := p.QueryRow(ctx, `SELECT attempts - waits FROM workflow_action_attempts WHERE execution_id = $1`, id).Scan(&counted); err != nil {
				t.Fatal(err)
			}
			if counted <= 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d errors still count after a successful check", counted)
			}
		}
		expect("lead", item.ID, "approved", "", 204, "")
		finish(id)
		// The next tests look for a parked job.
		integrations.ConfigureApprovals(approvals.New(p, worker))
	})

	t.Run("requester deleted their account", func(t *testing.T) {
		id := run(leadFlow)
		item := waitOpen("lead", id)
		parked(id)
		var email string
		if err := p.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, ids["admin"]).Scan(&email); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Exec(ctx, `UPDATE users SET deleted_at = now(), email = 'deleted-x@deleted.invalid' WHERE id = $1`, ids["admin"]); err != nil {
			t.Fatal(err)
		}
		shown := waitOpen("lead", id).RequestedBy
		if _, err := p.Exec(ctx, `UPDATE users SET deleted_at = NULL, email = $2 WHERE id = $1`, ids["admin"], email); err != nil {
			t.Fatal(err)
		}
		if shown != "" {
			t.Fatalf("requester shown as %q", shown)
		}
		expect("lead", item.ID, "approved", "", 204, "")
		finish(id)
	})

	t.Run("deletion and migration rollback", func(t *testing.T) {
		id := run(leadFlow)
		waitOpen("lead", id)
		if _, err := p.Exec(ctx, `UPDATE workspace_members SET role = 'Editor' WHERE user_id = $1`, ids["viewer"]); err != nil {
			t.Fatal(err)
		}
		if body := call("viewer", "DELETE", "/api/v1/workflows/"+leadFlow.ID, nil, 403, nil); !strings.Contains(body, `"administrator_required_to_delete"`) {
			t.Fatal(body)
		}
		if len(list("lead").Open) != 1 {
			t.Fatal("a refused deletion removed the request")
		}
		call("admin", "DELETE", "/api/v1/workflows/"+leadFlow.ID, nil, 204, nil)
		if len(list("lead").Open) != 0 {
			t.Fatal("a deleted workflow left its request behind")
		}
		for _, version := range []int64{29, 30} {
			if err := database.MigrateTo(ctx, p, version); err != nil {
				t.Fatalf("migrate to %d: %v", version, err)
			}
		}
	})
}

func mustJSON(v any) []byte { data, _ := json.Marshal(v); return data }
