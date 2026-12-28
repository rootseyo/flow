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
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/accounts"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// TestAgentTaskPolicy covers the workspace rule that only Administrators
// publish workflows with agent steps (ADR 0030).
func TestAgentTaskPolicy(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	inserter, err := queue.Inserter(p)
	if err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(p)
	password := rand.Text()
	sessions, ids := map[string]string{}, map[string]string{}
	roles := map[string]string{"admin": "Administrator", "second": "Administrator", "editor": "Editor", "operator": "Operator", "viewer": "Viewer"}
	names := []string{"admin", "second", "editor", "operator", "viewer", "outsider"}
	for _, name := range names {
		email := name + "@example.test"
		if err := store.CreateAccount(ctx, email, password, name, "UTC"); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := p.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	var workspace string
	if err := p.QueryRow(ctx, `SELECT workspace_id FROM workspace_members WHERE user_id = $1`, ids["admin"]).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	setRole := func(who, role string) {
		t.Helper()
		if _, err := p.Exec(ctx, `UPDATE workspace_members SET workspace_id = $1, role = $2 WHERE user_id = $3`, workspace, role, ids[who]); err != nil {
			t.Fatal(err)
		}
	}
	for name, role := range roles {
		setRole(name, role)
	}
	for _, name := range names {
		if sessions[name], err = store.Login(ctx, name+"@example.test", password); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), polling.NewManager(p, nil, inserter),
		server.WithWebhooks(webhook.New(p, inserter, quota.Limits{})), server.WithAccounts(accounts.New(&accounts.Config{}, p, store, nil, nil))))
	defer srv.Close()
	call := func(who, method, path string, body any, want int, out any) string {
		t.Helper()
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(mustJSON(body))
		}
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, reader)
		req.Header.Set("Content-Type", "application/json")
		if who != "" {
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: sessions[who]})
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s %s: got %d want %d: %s", who, method, path, res.StatusCode, want, data)
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatal(err)
			}
		}
		return string(data)
	}
	refused := func(who, method, path string, body any) {
		t.Helper()
		if data := call(who, method, path, body, 403, nil); !strings.Contains(data, `"administrator_required_for_agent_task"`) {
			t.Fatalf("%s %s %s: %s", who, method, path, data)
		}
	}
	const policies = "/api/v1/workspace/policies"
	type setting struct {
		AgentTasksAdminOnly bool `json:"agentTasksAdminOnly"`
	}
	set := func(on bool) {
		t.Helper()
		var got setting
		call("admin", "PUT", policies, setting{on}, 200, &got)
		if got.AgentTasksAdminOnly != on {
			t.Fatalf("the setting stayed %v", got)
		}
	}
	document := func(trigger, step string) json.RawMessage {
		return json.RawMessage(`{"schemaVersion": 1, "nodes": [{"id": "start", "type": "` + trigger + `", "config": {}}, ` + step + `], "edges": [{"from": "start", "to": "run"}]}`)
	}
	const (
		task  = `{"id": "run", "type": "agent.run", "config": {"agent": "server", "task": "restart"}}`
		label = `{"id": "run", "type": "agent.run", "config": {"label": "servers", "task": "restart"}}`
		plain = `{"id": "run", "type": "core.transform", "config": {"expression": "1"}}`
	)
	create := func(who string, definition json.RawMessage) string {
		t.Helper()
		var w workflow.Workflow
		call(who, "POST", "/api/v1/workflows", map[string]any{"name": "Policy " + rand.Text()[:8], "definition": definition}, 201, &w)
		return "/api/v1/workflows/" + w.ID
	}
	publish := func(base int, definition json.RawMessage) map[string]any {
		return map[string]any{"baseVersion": base, "definition": definition}
	}
	input := map[string]any{"input": map[string]any{}}
	version := func(n int) map[string]any { return map[string]any{"version": n} }

	// Off by default, readable by everyone, changed by administrators only.
	for _, who := range []string{"viewer", "editor", "outsider"} {
		var got setting
		if call(who, "GET", policies, nil, 200, &got); got.AgentTasksAdminOnly {
			t.Fatal("the rule must be off by default")
		}
	}
	for _, who := range []string{"viewer", "editor", "operator"} {
		call(who, "PUT", policies, setting{true}, 403, nil)
	}
	call("", "GET", policies, nil, 401, nil)
	call("admin", "PUT", policies, map[string]any{}, 400, nil)

	// From before the rule: an editor's active webhook and an administrator's flow.
	before := create("editor", document("core.webhook", task))
	call("editor", "PUT", before+"/activation", version(1), 200, nil)
	var hook struct {
		WebhookPath string `json:"webhookPath"`
	}
	call("editor", "POST", before+"/activation/webhook-token", nil, 200, &hook)
	trusted := create("second", document("core.trigger", task))

	set(true)
	set(true)
	set(false)
	set(true)
	var on, off int
	if err := p.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action LIKE '%_on'), count(*) FILTER (WHERE action LIKE '%_off') FROM audit_logs
		WHERE action LIKE 'policy.agent_tasks_admin_only_%' AND workspace_id = $1 AND actor_id = $2`, workspace, ids["admin"]).Scan(&on, &off); err != nil || on != 2 || off != 1 {
		t.Fatalf("audit entries: %d on, %d off, %v", on, off, err)
	}

	t.Run("publishing", func(t *testing.T) {
		for _, step := range []string{task, label} {
			refused("editor", "POST", "/api/v1/workflows", map[string]any{"name": "New", "definition": document("core.trigger", step)})
		}
		flow := create("editor", document("core.trigger", plain))
		call("editor", "POST", flow+"/versions", publish(1, document("core.trigger", plain)), 201, nil)
		// The editor's draft survives the refusal and an administrator publishes it.
		var draft workflow.Draft
		call("editor", "PUT", flow+"/draft", map[string]any{"revision": 0, "baseVersion": 2, "definition": document("core.trigger", task)}, 200, &draft)
		body := publish(2, document("core.trigger", task))
		body["draftRevision"] = draft.Revision
		refused("editor", "POST", flow+"/versions", body)
		var w workflow.Workflow
		if call("editor", "GET", flow, nil, 200, &w); w.LatestVersion != 2 {
			t.Fatalf("a refused publish left version %d", w.LatestVersion)
		}
		call("admin", "POST", flow+"/versions", body, 201, nil)
		// Everyone who may run workflows uses the administrator's version, but
		// an editor cannot change it while the task is in it.
		for _, who := range []string{"editor", "operator"} {
			call(who, "POST", flow+"/versions/3/executions", input, 202, nil)
		}
		refused("editor", "POST", flow+"/versions", publish(3, document("core.trigger", label)))
		call("editor", "POST", flow+"/versions", publish(3, document("core.trigger", plain)), 201, nil)
	})

	t.Run("versions from before the rule", func(t *testing.T) {
		for _, who := range []string{"editor", "operator"} {
			refused(who, "POST", before+"/versions/1/executions", input)
			refused(who, "PUT", before+"/activation", version(1))
			refused(who, "POST", before+"/activation/webhook-token", nil)
		}
		// Automation that was already active keeps working until someone changes it.
		call("", "POST", hook.WebhookPath, map[string]any{}, 202, nil)
		// An administrator takes responsibility by publishing it again.
		call("admin", "POST", before+"/versions/1/executions", input, 202, nil)
		call("admin", "POST", before+"/versions", publish(1, document("core.webhook", task)), 201, nil)
		call("editor", "PUT", before+"/activation", version(2), 200, nil)
		refused("editor", "PUT", before+"/activation", version(1))
	})

	t.Run("later role changes", func(t *testing.T) {
		// What counts is the role at the time of publishing.
		setRole("second", "Editor")
		setRole("editor", "Administrator")
		defer func() { setRole("second", "Administrator"); setRole("editor", "Editor") }()
		call("operator", "POST", trusted+"/versions/1/executions", input, 202, nil)
		refused("second", "POST", trusted+"/versions", publish(1, document("core.trigger", task)))
		refused("operator", "POST", before+"/versions/1/executions", input)
	})

	t.Run("other workspaces and turning it off", func(t *testing.T) {
		setOutsider := func(role string) {
			t.Helper()
			if _, err := p.Exec(ctx, `UPDATE workspace_members SET role = $1 WHERE user_id = $2`, role, ids["outsider"]); err != nil {
				t.Fatal(err)
			}
		}
		setOutsider("Editor")
		defer setOutsider("Administrator")
		create("outsider", document("core.trigger", task))
		set(false)
		defer set(true)
		create("editor", document("core.trigger", task))
		call("operator", "POST", before+"/versions/1/executions", input, 202, nil)
	})

	if *browser {
		t.Run("browser", func(t *testing.T) {
			set(false)
			flow := create("editor", document("core.trigger", task))
			browserCtx, cancelBrowser := context.WithTimeout(ctx, 90*time.Second)
			defer cancelBrowser()
			cmd := exec.CommandContext(browserCtx, "npm", "run", "test:e2e", "--", "policies.spec.ts")
			cmd.Dir = "../web"
			cmd.Env = append(os.Environ(), "BRIGHTFLOW_TEST_URL="+srv.URL, "BRIGHTFLOW_TEST_POLICY_PASSWORD="+password,
				"BRIGHTFLOW_TEST_POLICY_WORKFLOW="+strings.TrimPrefix(flow, "/api/v1/workflows/"))
			if *browserChannel != "" {
				cmd.Env = append(cmd.Env, "BRIGHTFLOW_BROWSER_CHANNEL="+*browserChannel)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("policy browser test: %v\n%s", err, out)
			}
		})
	}

	t.Run("migration", func(t *testing.T) {
		if err := database.MigrateTo(ctx, p, 30); err != nil {
			t.Fatal(err)
		}
		if err := database.Migrate(ctx, p); err != nil {
			t.Fatal(err)
		}
		// Existing versions are judged by the publisher's present role; the rule starts off.
		rows := map[string]bool{before: false, trusted: true}
		for path, want := range rows {
			var got bool
			if err := p.QueryRow(ctx, `SELECT admin_published FROM workflow_versions WHERE workflow_id = $1 AND version = 1`, strings.TrimPrefix(path, "/api/v1/workflows/")).Scan(&got); err != nil || got != want {
				t.Fatalf("%s: admin_published %v, want %v (%v)", path, got, want, err)
			}
		}
		var got setting
		if call("viewer", "GET", policies, nil, 200, &got); got.AgentTasksAdminOnly {
			t.Fatal("the migrated rule must be off")
		}
	})
}
