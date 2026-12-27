package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/ai"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent"
	"github.com/BrightNetworks-kr/B-Flow/internal/aiagent"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/operator"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

const aiGoodKey = "sk-ant-good-key-123456"

// mockAI answers like the Anthropic Messages API: the answer is a JSON object
// echoing the prompt.
type mockAI struct {
	requests atomic.Int32
	lastBody atomic.Value
	// sent counts requests by prompt.
	mu   sync.Mutex
	sent map[string]int
}

func (m *mockAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.requests.Add(1)
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("X-Test-Host") != "api.anthropic.com" || r.Header.Get("Anthropic-Version") == "" {
		w.WriteHeader(400)
		return
	}
	if r.Header.Get("X-Api-Key") != aiGoodKey {
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
		return
	}
	switch r.URL.Path {
	case "/v1/models":
		_, _ = io.WriteString(w, `{"data":[{"id":"claude-sonnet-5-5"},{"id":"claude-opus-5-5"}]}`)
	case "/v1/messages":
		var body struct {
			Model    string `json:"model"`
			System   string `json:"system"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		data, _ := io.ReadAll(r.Body)
		m.lastBody.Store(string(data))
		_ = json.Unmarshal(data, &body)
		if body.Model == "claude-missing" {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"not_found_error"}}`)
			return
		}
		prompt := body.Messages[0].Content
		m.mu.Lock()
		if m.sent == nil {
			m.sent = map[string]int{}
		}
		m.sent[prompt]++
		m.mu.Unlock()
		special := ""
		switch prompt {
		case "nul":
			special = "a\x00b"
		case "nul in JSON":
			special = `{"a":"\u0000"}`
		case "deep":
			special = strings.Repeat("[", 40) + strings.Repeat("]", 40)
		case "slow":
			// Leaves the job too little time for another step.
			time.Sleep(6 * time.Second)
		case "slow test":
			time.Sleep(3 * time.Second)
		}
		if special != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": body.Model, "stop_reason": "end_turn", "content": []map[string]any{{"type": "text", "text": special}},
				"usage": map[string]int{"input_tokens": 12, "output_tokens": 5},
			})
			return
		}
		answer, _ := json.Marshal(map[string]string{"echo": body.Messages[0].Content, "system": body.System})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": body.Model, "stop_reason": "end_turn",
			"content": []map[string]any{{"type": "text", "text": "```json\n" + string(answer) + "\n```"}},
			"usage":   map[string]int{"input_tokens": 12, "output_tokens": 5},
		})
	default:
		w.WriteHeader(404)
	}
}

func TestAIAgents(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	mock := &mockAI{}
	upstream := httptest.NewTLSServer(mock)
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		copy := req.Clone(req.Context())
		copy.Header.Set("X-Test-Host", req.URL.Hostname())
		copy.URL.Host = target.Host
		return upstream.Client().Transport.RoundTrip(copy)
	})}
	var rawKey [32]byte
	rand.Read(rawKey[:])
	key, _ := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	service := aiagent.New(p, key, ai.New(client))
	integrations.ConfigureAI(service)
	defer integrations.ConfigureAI(nil)

	store := auth.NewStore(p)
	inserter, _ := queue.Inserter(p)
	master, err := agent.LoadMaster(p, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := master.EnableEnrollment(); err != nil {
		t.Fatal(err)
	}
	master.PremiumOnly = true
	handler := server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), nil,
		server.WithAIAgents(service), server.WithAgents(master))
	srv := httptest.NewServer(handler)
	defer srv.Close()
	worker, err := queue.New(p, queue.Config{Workers: 2, Workflows: true, RetryPolicy: fastRetry{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { stopWorker(t, worker) }()

	var ownerPassword string
	signIn := func(email string) (string, auth.Identity) {
		t.Helper()
		password := rand.Text()
		if ownerPassword == "" {
			ownerPassword = password
		}
		if err := store.CreateAccount(ctx, email, password, "AI", "UTC"); err != nil {
			t.Fatal(err)
		}
		session, err := store.Login(ctx, email, password)
		if err != nil {
			t.Fatal(err)
		}
		me, err := store.Me(ctx, session)
		if err != nil {
			t.Fatal(err)
		}
		return session, me
	}
	session, owner := signIn("ai-owner@example.test")
	otherSession, _ := signIn("ai-other@example.test")
	callAs := func(session, method, path string, body any, want int, out any) string {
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
		return string(data)
	}
	call := func(method, path string, body any, want int, out any) string {
		t.Helper()
		return callAs(session, method, path, body, want, out)
	}

	t.Run("manage", func(t *testing.T) {
		call("POST", "/api/v1/ai-agents", map[string]any{"name": "Writer", "provider": "anthropic", "model": "claude-opus-5-5"}, 422, nil)
		call("POST", "/api/v1/ai-agents", map[string]any{"name": "Writer", "provider": "mistral", "model": "x", "apiKey": aiGoodKey}, 422, nil)
		call("POST", "/api/v1/ai-agents", map[string]any{"name": "Writer", "provider": "anthropic", "model": "../etc", "apiKey": aiGoodKey}, 422, nil)
		var bad struct{ ID string }
		call("POST", "/api/v1/ai-agents", map[string]any{"name": "Broken", "provider": "anthropic", "model": "claude-opus-5-5", "apiKey": "sk-ant-wrong-key-000"}, 201, &bad)
		var test struct {
			OK    bool
			Error string
		}
		call("POST", "/api/v1/ai-agents/"+bad.ID+"/test", map[string]any{}, 200, &test)
		if test.OK || test.Error != "ai_authentication_failed" {
			t.Fatalf("wrong key test: %+v", test)
		}
		call("DELETE", "/api/v1/ai-agents/"+bad.ID, nil, 204, nil)
		call("DELETE", "/api/v1/ai-agents/"+bad.ID, nil, 404, nil)
		var models struct{ Items []string }
		call("POST", "/api/v1/ai-agents/models", map[string]any{"provider": "anthropic", "apiKey": aiGoodKey}, 200, &models)
		if strings.Join(models.Items, ",") != "claude-opus-5-5,claude-sonnet-5-5" {
			t.Fatalf("models: %v", models.Items)
		}
		call("POST", "/api/v1/ai-agents/models", map[string]any{"provider": "anthropic", "apiKey": "sk-ant-wrong-key-000"}, 502, nil)
	})

	var created struct{ ID string }
	call("POST", "/api/v1/ai-agents", map[string]any{"name": "Writer", "provider": "anthropic", "model": "claude-sonnet-5-5", "systemPrompt": "Be brief", "apiKey": aiGoodKey}, 201, &created)
	call("POST", "/api/v1/ai-agents", map[string]any{"name": "Writer", "provider": "anthropic", "model": "claude-sonnet-5-5", "apiKey": aiGoodKey}, 409, nil)

	t.Run("key is stored encrypted and never returned", func(t *testing.T) {
		list := call("GET", "/api/v1/ai-agents", nil, 200, nil)
		if strings.Contains(list, aiGoodKey) || !strings.Contains(list, `"keyHint":"…3456"`) || !strings.Contains(list, `"enabled":true`) {
			t.Fatalf("list: %s", list)
		}
		var raw []byte
		if err := p.QueryRow(ctx, "SELECT key_ciphertext FROM ai_agents WHERE id = $1", created.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(aiGoodKey)) {
			t.Fatal("key stored in plaintext")
		}
		// Another workspace sees nothing and cannot use it.
		other := callAs(otherSession, "GET", "/api/v1/ai-agents", nil, 200, nil)
		if strings.Contains(other, created.ID) {
			t.Fatal("agent visible to another workspace")
		}
		callAs(otherSession, "POST", "/api/v1/ai-agents/"+created.ID+"/test", map[string]any{}, 404, nil)
		callAs(otherSession, "GET", "/api/v1/ai-agents/"+created.ID+"/calls", nil, 404, nil)
	})

	t.Run("test run and model change", func(t *testing.T) {
		var test struct {
			OK     bool
			Result struct {
				Text         string
				Model        string
				InputTokens  int
				OutputTokens int
			}
		}
		call("POST", "/api/v1/ai-agents/"+created.ID+"/test", map[string]any{"prompt": "ping"}, 200, &test)
		if !test.OK || !strings.Contains(test.Result.Text, `"echo":"ping"`) || !strings.Contains(test.Result.Text, `"system":"Be brief"`) || test.Result.OutputTokens != 5 {
			t.Fatalf("test run: %+v", test)
		}
		// Changing the model keeps the key.
		call("PUT", "/api/v1/ai-agents/"+created.ID, map[string]any{"name": "Writer", "model": "claude-missing", "systemPrompt": ""}, 204, nil)
		call("POST", "/api/v1/ai-agents/"+created.ID+"/test", map[string]any{}, 200, &test)
		if test.OK {
			t.Fatal("missing model should fail")
		}
		call("PUT", "/api/v1/ai-agents/"+created.ID, map[string]any{"name": "Writer", "model": "claude-opus-5-5", "systemPrompt": ""}, 204, nil)
		var items struct {
			Items []aiagent.Agent
		}
		call("GET", "/api/v1/ai-agents", nil, 200, &items)
		if len(items.Items) != 1 || items.Items[0].Model != "claude-opus-5-5" || items.Items[0].LastTestOK == nil || *items.Items[0].LastTestOK ||
			items.Items[0].LastError != "ai_model_not_found" || items.Items[0].Usage.Calls != 2 || items.Items[0].Usage.Failures != 1 {
			t.Fatalf("agent after tests: %+v", items.Items)
		}
	})

	t.Run("workflow step", func(t *testing.T) {
		definition := `{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},` +
			`{"id":"ask","type":"ai.prompt","config":{"aiAgentId":"` + created.ID + `","prompt":"Summarize {{ input.key }} with {{ input.fields }}","maxTokens":500}},` +
			`{"id":"use","type":"core.transform","config":{"expression":"nodes.ask.json.echo"}}],` +
			`"edges":[{"from":"start","to":"ask"},{"from":"ask","to":"use"}]}`
		var workflowCreated struct{ ID string }
		call("POST", "/api/v1/workflows", map[string]any{"name": "AI", "definition": json.RawMessage(definition)}, 201, &workflowCreated)
		var execution struct{ ID string }
		call("POST", "/api/v1/workflows/"+workflowCreated.ID+"/versions/1/executions", map[string]any{"input": map[string]any{"key": "BF-7", "fields": map[string]any{"priority": "High"}}}, 202, &execution)
		var result executionView
		for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			call("GET", "/api/v1/executions/"+execution.ID, nil, 200, &result)
			if result.Status != "queued" && result.Status != "running" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("workflow did not finish")
			}
		}
		if result.Status != "succeeded" {
			t.Fatalf("execution %s: %s %s", result.Status, result.ErrorCode, result.statuses())
		}
		if got := result.output("use"); got != `"Summarize BF-7 with {\"priority\":\"High\"}"` {
			t.Fatalf("transform output %s", got)
		}
		if out := result.output("ask"); !strings.Contains(out, `"inputTokens":12`) || !strings.Contains(out, `"provider":"anthropic"`) {
			t.Fatalf("ask output %s", out)
		}
		body, _ := mock.lastBody.Load().(string)
		if !strings.Contains(body, `"max_tokens":500`) || strings.Contains(body, "system") {
			t.Fatalf("provider request %s", body)
		}
		var calls struct {
			Items []aiagent.Call
			Days  []aiagent.Day
		}
		call("GET", "/api/v1/ai-agents/"+created.ID+"/calls?limit=2", nil, 200, &calls)
		if len(calls.Items) != 2 || calls.Items[0].Source != "workflow" || calls.Items[0].ExecutionID != execution.ID || calls.Items[0].NodeID != "ask" ||
			!strings.Contains(calls.Items[0].Response, "BF-7") || calls.Items[0].InputTokens != 12 {
			t.Fatalf("calls: %+v", calls.Items)
		}
		if len(calls.Days) != 1 || calls.Days[0].Calls != 3 || calls.Days[0].OutputTokens != 10 {
			t.Fatalf("daily usage: %+v", calls.Days)
		}
		var older struct{ Items []aiagent.Call }
		call("GET", "/api/v1/ai-agents/"+created.ID+"/calls?before="+jsonNumber(calls.Items[1].ID), nil, 200, &older)
		if len(older.Items) != 1 || older.Items[0].Source != "test" {
			t.Fatalf("older calls: %+v", older.Items)
		}
	})

	// The Agents page and the editor in Chrome, before the plan changes.
	if *browser {
		browserCtx, cancelBrowser := context.WithTimeout(ctx, 90*time.Second)
		defer cancelBrowser()
		cmd := exec.CommandContext(browserCtx, "npm", "run", "test:e2e", "--", "ai.spec.ts")
		cmd.Dir = "../web"
		cmd.Env = append(os.Environ(), "BRIGHTFLOW_TEST_URL="+srv.URL, "BRIGHTFLOW_TEST_AI_EMAIL=ai-owner@example.test",
			"BRIGHTFLOW_TEST_AI_PASSWORD="+ownerPassword, "BRIGHTFLOW_TEST_AI_KEY="+aiGoodKey)
		if *browserChannel != "" {
			cmd.Env = append(cmd.Env, "BRIGHTFLOW_BROWSER_CHANNEL="+*browserChannel)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("AI agent browser test: %v\n%s", err, out)
		}
		t.Log(string(out))
	}

	// Every request is billed, so an answer must never be thrown away and asked for again.
	t.Run("one billed request per step", func(t *testing.T) {
		ask := func(id, prompt string) string {
			return `{"id":"` + id + `","type":"ai.prompt","config":{"aiAgentId":"` + created.ID + `","prompt":"` + prompt + `"}}`
		}
		run := func(name, nodes, edges string) executionView {
			t.Helper()
			var w, execution struct{ ID string }
			call("POST", "/api/v1/workflows", map[string]any{"name": name, "definition": json.RawMessage(
				`{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},` + nodes + `],"edges":[{"from":"start","to":"a"}` + edges + `]}`)}, 201, &w)
			call("POST", "/api/v1/workflows/"+w.ID+"/versions/1/executions", map[string]any{"input": map[string]any{}}, 202, &execution)
			var result executionView
			for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
				call("GET", "/api/v1/executions/"+execution.ID, nil, 200, &result)
				if result.Status != "queued" && result.Status != "running" {
					break
				}
			}
			if result.Status != "succeeded" {
				t.Fatalf("%s: %s %s", name, result.Status, result.ErrorCode)
			}
			return result
		}
		once := func(prompt string) {
			t.Helper()
			mock.mu.Lock()
			sent := mock.sent[prompt]
			mock.mu.Unlock()
			var recorded int
			if err := p.QueryRow(ctx, `SELECT count(*) FROM ai_agent_calls WHERE prompt = $1`, prompt).Scan(&recorded); err != nil {
				t.Fatal(err)
			}
			if sent != 1 || recorded != 1 {
				t.Fatalf("%q: %d requests, %d recorded", prompt, sent, recorded)
			}
		}
		result := run("NUL", ask("a", "nul"), "")
		if out := result.output("a"); !strings.Contains(out, `"text":"ab"`) {
			t.Fatal(out)
		}
		once("nul")
		for _, prompt := range []string{"deep", "nul in JSON"} {
			result = run(prompt, ask("a", prompt), "")
			if out := result.output("a"); strings.Contains(out, `"json"`) || !strings.Contains(out, `"text"`) {
				t.Fatalf("%s: %s", prompt, out)
			}
			once(prompt)
		}
		result = run("Slow", ask("a", "slow")+","+ask("b", "after slow"), `,{"from":"a","to":"b"}`)
		once("slow")
		once("after slow")
		var visits int
		if err := p.QueryRow(ctx, `SELECT coalesce((j.metadata->>'snoozes')::int, 0) FROM river_job j JOIN workflow_executions e ON e.job_id = j.id WHERE e.id = $1`, result.ID).Scan(&visits); err != nil {
			t.Fatal(err)
		}
		if visits != 1 {
			t.Fatalf("the second step should start in a new job visit, got %d", visits)
		}
		// A call that cannot be recorded still returns its answer.
		if _, err := p.Exec(ctx, `ALTER TABLE ai_agent_calls ADD CONSTRAINT refuse CHECK (prompt <> 'unrecorded') NOT VALID`); err != nil {
			t.Fatal(err)
		}
		defer p.Exec(ctx, `ALTER TABLE ai_agent_calls DROP CONSTRAINT refuse`)
		run("Unrecorded", ask("a", "unrecorded"), "")
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if mock.sent["unrecorded"] != 1 {
			t.Fatalf("%d requests", mock.sent["unrecorded"])
		}
	})

	t.Run("long system prompt and slow test run", func(t *testing.T) {
		agent := func(system string) map[string]any {
			return map[string]any{"name": "Long", "provider": "anthropic", "model": "claude-sonnet-5-5", "systemPrompt": system, "apiKey": aiGoodKey}
		}
		var long struct{ ID string }
		call("POST", "/api/v1/ai-agents", agent(strings.Repeat("가", ai.MaxSystem)), 201, &long)
		call("PUT", "/api/v1/ai-agents/"+long.ID, agent(strings.Repeat("나", ai.MaxSystem)), 204, nil)
		call("PUT", "/api/v1/ai-agents/"+long.ID, agent(strings.Repeat("나", ai.MaxSystem+1)), 422, nil)
		call("PUT", "/api/v1/ai-agents/"+long.ID, agent("a\x00b"), 422, nil)
		var test struct{ OK bool }
		call("POST", "/api/v1/ai-agents/"+long.ID+"/test", map[string]any{"prompt": strings.Repeat("다", 10_000)}, 200, &test)
		if !test.OK {
			t.Fatal("a long test prompt failed")
		}
		// The answer takes longer than the server's read and write timeouts.
		impatient := httptest.NewUnstartedServer(handler)
		impatient.Config.ReadTimeout, impatient.Config.WriteTimeout = time.Second, time.Second
		impatient.Start()
		defer impatient.Close()
		req, _ := http.NewRequestWithContext(ctx, "POST", impatient.URL+"/api/v1/ai-agents/"+long.ID+"/test", strings.NewReader(`{"prompt":"slow test"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: session})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&test); err != nil || !test.OK {
			t.Fatalf("slow test run: %d %+v %v", res.StatusCode, test, err)
		}
		call("DELETE", "/api/v1/ai-agents/"+long.ID, nil, 204, nil)
	})

	t.Run("machine agents are premium", func(t *testing.T) {
		var inventory struct {
			Premium struct{ Required, Active bool }
		}
		call("GET", "/api/v1/agents", nil, 200, &inventory)
		if !inventory.Premium.Required || inventory.Premium.Active {
			t.Fatalf("premium: %+v", inventory.Premium)
		}
		codeHash := hex.EncodeToString(make([]byte, 32))
		registration := map[string]any{"name": "builder", "codeHash": codeHash, "tasks": []string{"build"}}
		if !strings.Contains(call("POST", "/api/v1/agents", registration, 403, nil), "premium_required") {
			t.Fatal("expected premium_required")
		}
		_, err := master.Perform(ctx, workflow.ActionCall{Workspace: owner.WorkspaceID, ExecutionID: "00000000-0000-4000-8000-000000000001", NodeID: "run", Params: map[string]any{"agent": "builder", "task": "build"}})
		var failure *workflow.ActionError
		if !errors.As(err, &failure) || failure.Code != "premium_required" || !failure.Permanent {
			t.Fatalf("agent step without premium: %v", err)
		}
		ops := operator.New(p, nil)
		if err := ops.SetPlan(ctx, owner.WorkspaceID, "gold"); err == nil {
			t.Fatal("unknown plan accepted")
		}
		if err := ops.SetPlan(ctx, owner.WorkspaceID, "premium"); err != nil {
			t.Fatal(err)
		}
		call("GET", "/api/v1/agents", nil, 200, &inventory)
		if !inventory.Premium.Active {
			t.Fatal("premium not active after the plan change")
		}
		call("POST", "/api/v1/agents", registration, 204, nil)
	})

	t.Run("migration 00029 rolls back with data and applies again", func(t *testing.T) {
		var other struct{ ID string }
		call("POST", "/api/v1/ai-agents", map[string]any{"name": "Kept", "provider": "openai", "model": "gpt-4.1", "apiKey": "sk-openai-123456"}, 201, &other)
		if err := database.MigrateTo(ctx, p, 28); err != nil {
			t.Fatal(err)
		}
		var tables int
		if err := p.QueryRow(ctx, "SELECT count(*) FROM information_schema.columns WHERE table_name = 'workspaces' AND column_name = 'plan'").Scan(&tables); err != nil || tables != 0 {
			t.Fatalf("plan column after rollback: %d %v", tables, err)
		}
		if err := database.Migrate(ctx, p); err != nil {
			t.Fatal(err)
		}
		var plan string
		if err := p.QueryRow(ctx, "SELECT plan FROM workspaces WHERE id = $1", owner.WorkspaceID).Scan(&plan); err != nil || plan != "standard" {
			t.Fatalf("plan after re-apply: %q %v", plan, err)
		}
		if err := operator.New(p, nil).SetPlan(ctx, owner.WorkspaceID, "premium"); err != nil {
			t.Fatal(err)
		}
		call("POST", "/api/v1/ai-agents", map[string]any{"name": "Writer", "provider": "anthropic", "model": "claude-opus-5-5", "apiKey": aiGoodKey}, 201, &created)
	})

	t.Run("delete removes history", func(t *testing.T) {
		call("POST", "/api/v1/ai-agents/"+created.ID+"/test", map[string]any{}, 200, nil)
		call("DELETE", "/api/v1/ai-agents/"+created.ID, nil, 204, nil)
		var n int
		if err := p.QueryRow(ctx, "SELECT count(*) FROM ai_agent_calls WHERE ai_agent_id = $1", created.ID).Scan(&n); err != nil || n != 0 {
			t.Fatalf("calls left: %d %v", n, err)
		}
	})
}

func jsonNumber(n int64) string {
	data, _ := json.Marshal(n)
	return string(data)
}
