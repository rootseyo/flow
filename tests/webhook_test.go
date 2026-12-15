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
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

// TestWebhookTrigger covers inbound webhooks (ADR 0026): activation and the
// once-shown URL, delivery without a session and across origins, the
// payload and hidden headers, idempotency, input checks, a URL kept across
// versions, rotation, the separate listener, rate and execution limits,
// suspension, deactivation and the migration rollback.
func TestWebhookTrigger(t *testing.T) {
	integrations.Register()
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
	// Eight executions a month: the ninth accepted request is over the limit.
	limits := quota.Limits{MonthlyExecutions: 8}
	hooks := webhook.New(p, inserter, limits)
	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), polling.NewManager(p, nil, inserter), server.WithWebhooks(hooks)))
	defer srv.Close()
	worker, err := queue.New(p, queue.Config{Workers: 2, Workflows: true, RetryPolicy: fastRetry{}})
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
	type hookResponse struct {
		status int
		body   string
		result webhook.Result
	}
	// send posts without a session, as an outside service would.
	send := func(base, path, contentType, body string, header map[string]string) hookResponse {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "POST", base+path, strings.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		out := hookResponse{status: res.StatusCode, body: string(data)}
		json.Unmarshal(data, &out.result)
		return out
	}
	scalar := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	output := func(execution string) string {
		t.Helper()
		var status, out string
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			p.QueryRow(ctx, `SELECT x.status, coalesce(n.output::text, '') FROM workflow_executions x
				LEFT JOIN workflow_node_executions n ON n.execution_id = x.id AND n.node_id = 'read' WHERE x.id = $1`, execution).Scan(&status, &out)
			if status == "succeeded" || status == "failed" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("execution %s did not finish", execution)
			}
		}
		if status != "succeeded" {
			t.Fatalf("execution %s %s", execution, status)
		}
		return out
	}
	definition := func(tag string) json.RawMessage {
		return json.RawMessage(`{"schemaVersion": 1, "nodes": [
		  {"id": "hook", "type": "core.webhook", "config": {}},
		  {"id": "read", "type": "core.transform", "config": {"expression": "{'tag': '` + tag + `', 'type': input.type, 'source': input.source, 'name': has(input.payload.body.name) ? input.payload.body.name : '', 'headers': input.payload.headers, 'query': input.payload.query}"}}
		], "edges": [{"from": "hook", "to": "read"}]}`)
	}

	var w workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "Inbound", "definition": definition("v1")}, 201, &w)
	var activation polling.Activation
	activation = polling.Activation{}
	call("PUT", "/api/v1/workflows/"+w.ID+"/activation", map[string]any{"version": 1}, 200, &activation)
	if activation.Kind != "webhook" || !strings.HasPrefix(activation.WebhookPath, webhook.PathPrefix) || len(activation.WebhookPath) != len(webhook.PathPrefix)+43 {
		t.Fatalf("activation %+v", activation)
	}
	path := activation.WebhookPath
	if !strings.HasSuffix(path, activation.WebhookHint) {
		t.Fatal("the hint must be the end of the token")
	}
	// Only the hash is stored, and the URL is not shown again.
	if scalar(`SELECT count(*) FROM webhook_subscriptions WHERE token_hash = sha256(convert_to($1, 'UTF8'))`, strings.TrimPrefix(path, webhook.PathPrefix)) != 1 ||
		scalar(`SELECT count(*) FROM webhook_subscriptions WHERE position(convert_to($1, 'UTF8') in token_hash) > 0`, strings.TrimPrefix(path, webhook.PathPrefix)) != 0 {
		t.Fatal("token must be stored as its SHA-256 only")
	}
	activation = polling.Activation{}
	call("GET", "/api/v1/workflows/"+w.ID+"/activation", nil, 200, &activation)
	if activation.WebhookPath != "" || activation.Kind != "webhook" || activation.LastReceivedAt != nil {
		t.Fatalf("stored activation %+v", activation)
	}

	// A request without a session, from another origin, with credentials in headers.
	got := send(srv.URL, path+"?source=ci&source=other", "application/json; charset=utf-8", `{"name": "build-42"}`, map[string]string{
		"Authorization": "Bearer secret-value", "Cookie": "a=b", "X-Forwarded-For": "10.0.0.1", "X-Build": "42",
		"Origin": "https://elsewhere.example", "Sec-Fetch-Site": "cross-site",
	})
	if got.status != 202 || got.result.ExecutionID == "" || got.result.EventID == "" {
		t.Fatalf("first delivery: %d %s", got.status, got.body)
	}
	out := output(got.result.ExecutionID)
	for _, want := range []string{`"name":"build-42"`, `"tag":"v1"`, `"type":"webhook.received"`, `"source":"webhook"`, `"x-build":"42"`, `"query":{"source":"ci"}`} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %s: %s", want, out)
		}
	}
	for _, hidden := range []string{"secret-value", "authorization", "cookie", "x-forwarded-for", "10.0.0.1"} {
		if strings.Contains(out, hidden) || scalar(`SELECT count(*) FROM normalized_events WHERE payload::text LIKE '%' || $1 || '%'`, hidden) != 0 {
			t.Fatalf("%s must not reach the workflow or the event store", hidden)
		}
	}
	activation = polling.Activation{}
	call("GET", "/api/v1/workflows/"+w.ID+"/activation", nil, 200, &activation)
	if activation.LastReceivedAt == nil {
		t.Fatal("lastReceivedAt not recorded")
	}

	// Test inputs (TASKS: test trigger): the latest event-started run and the
	// trigger's example. A manual run is not an event.
	call("POST", "/api/v1/workflows/"+w.ID+"/versions/1/executions", map[string]any{"input": map[string]any{"manual": true}}, 202, nil)
	var samples struct {
		Latest *struct {
			ExecutionID string          `json:"executionId"`
			Input       json.RawMessage `json:"input"`
		} `json:"latest"`
		Example json.RawMessage `json:"example"`
	}
	call("GET", "/api/v1/workflows/"+w.ID+"/sample-inputs?trigger=core.webhook", nil, 200, &samples)
	if samples.Latest == nil || samples.Latest.ExecutionID != got.result.ExecutionID || !strings.Contains(string(samples.Latest.Input), `"build-42"`) ||
		!strings.Contains(string(samples.Example), `"webhook.received"`) {
		t.Fatalf("sample inputs: %+v %s", samples.Latest, samples.Example)
	}
	// The example runs as a manual input.
	var run workflow.Execution
	call("POST", "/api/v1/workflows/"+w.ID+"/versions/1/executions", map[string]any{"input": samples.Example}, 202, &run)
	if out := output(run.ID); !strings.Contains(out, `"x-request-id":"b7c1e2"`) {
		t.Fatalf("example run output: %s", out)
	}
	samples.Latest, samples.Example = nil, nil
	call("GET", "/api/v1/workflows/"+w.ID+"/sample-inputs?trigger=core.trigger", nil, 200, &samples)
	if samples.Example != nil || samples.Latest == nil {
		t.Fatalf("manual trigger samples: %+v %s", samples.Latest, samples.Example)
	}
	call("GET", "/api/v1/workflows/00000000-0000-0000-0000-000000000000/sample-inputs", nil, 404, nil)
	call("GET", "/api/v1/workflows/"+w.ID+"/sample-inputs?trigger="+strings.Repeat("x", 101), nil, 400, nil)

	// The same Idempotency-Key starts one run.
	first := send(srv.URL, path, "application/json", `{"name": "once"}`, map[string]string{"Idempotency-Key": "delivery-7"})
	again := send(srv.URL, path, "application/json", `{"name": "once"}`, map[string]string{"Idempotency-Key": "delivery-7"})
	if first.status != 202 || again.status != 200 || !again.result.Duplicate || again.result.ExecutionID != "" {
		t.Fatalf("idempotency: %d %s / %d %s", first.status, first.body, again.status, again.body)
	}
	output(first.result.ExecutionID)

	// Input checks. None of these starts a run.
	before := scalar(`SELECT count(*) FROM workflow_executions`)
	for name, c := range map[string]struct {
		path, contentType, body string
		header                  map[string]string
		want                    int
		code                    string
	}{
		"unknown token":   {webhook.PathPrefix + strings.Repeat("A", 43), "application/json", `{}`, nil, 404, "webhook_not_found"},
		"malformed token": {webhook.PathPrefix + "short", "application/json", `{}`, nil, 404, "webhook_not_found"},
		"not json":        {path, "text/plain", `hello`, nil, 415, "json_required"},
		"invalid json":    {path, "application/json", `{"name":`, nil, 400, "invalid_json"},
		"too large":       {path, "application/json", `{"name": "` + strings.Repeat("x", 49<<10) + `"}`, nil, 413, "webhook_payload_too_large"},
		"bad key":         {path, "application/json", `{}`, map[string]string{"Idempotency-Key": strings.Repeat("k", 129)}, 400, "invalid_idempotency_key"},
	} {
		if got := send(srv.URL, c.path, c.contentType, c.body, c.header); got.status != c.want || !strings.Contains(got.body, c.code) {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
	if scalar(`SELECT count(*) FROM workflow_executions`) != before {
		t.Fatal("rejected requests must not start runs")
	}

	// A new version keeps the URL and runs the new version.
	call("POST", "/api/v1/workflows/"+w.ID+"/versions", map[string]any{"baseVersion": 1, "definition": definition("v2")}, 201, nil)
	activation = polling.Activation{}
	call("PUT", "/api/v1/workflows/"+w.ID+"/activation", map[string]any{"version": 2}, 200, &activation)
	if activation.WebhookPath != "" || activation.Version != 2 {
		t.Fatalf("re-activation must keep the URL: %+v", activation)
	}
	got = send(srv.URL, path, "application/json", `{"name": "after-publish"}`, nil)
	if got.status != 202 || !strings.Contains(output(got.result.ExecutionID), `"tag":"v2"`) {
		t.Fatalf("version 2 via the same URL: %d %s", got.status, got.body)
	}
	var list struct {
		Items []struct {
			ID          string `json:"id"`
			TriggerKind string `json:"triggerKind"`
		} `json:"items"`
	}
	call("GET", "/api/v1/workflows", nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].TriggerKind != "webhook" {
		t.Fatalf("workflow list: %+v", list.Items)
	}

	// Rotation: the old URL stops at once, the new one works, also on the separate listener.
	activation = polling.Activation{}
	call("POST", "/api/v1/workflows/"+w.ID+"/activation/webhook-token", nil, 200, &activation)
	if activation.WebhookPath == "" || activation.WebhookPath == path {
		t.Fatalf("rotation: %+v", activation)
	}
	if got := send(srv.URL, path, "application/json", `{}`, nil); got.status != 404 {
		t.Fatalf("old URL after rotation: %d", got.status)
	}
	path = activation.WebhookPath
	separate := httptest.NewServer(server.WebhookHandler(p, hooks, 0))
	defer separate.Close()
	got = send(separate.URL, path, "application/json", `{"name": "separate"}`, nil)
	if got.status != 202 {
		t.Fatalf("separate listener: %d %s", got.status, got.body)
	}
	output(got.result.ExecutionID)
	if res, err := http.Get(separate.URL + "/api/v1/auth/me"); err != nil || res.StatusCode != 404 {
		t.Fatal("the webhook listener must serve nothing but webhooks")
	}
	if n := scalar(`SELECT count(*) FROM audit_logs WHERE action = 'workflow.webhook_rotated'`); n != 1 {
		t.Fatalf("rotation audit entries: %d", n)
	}

	// The monthly execution limit (manual runs above count too): the request is kept as a suppressed delivery.
	for scalar(`SELECT count(*) FROM workflow_executions`) < 8 {
		if got := send(srv.URL, path, "application/json", `{"name": "fill"}`, nil); got.status != 202 {
			t.Fatalf("filling the limit: %d %s", got.status, got.body)
		}
	}
	got = send(srv.URL, path, "application/json", `{"name": "over"}`, nil)
	if got.status != 429 || !strings.Contains(got.body, "execution_limit_reached") ||
		scalar(`SELECT count(*) FROM event_deliveries WHERE workflow_id = $1 AND suppressed = 'execution_limit'`, w.ID) != 1 {
		t.Fatalf("over the limit: %d %s", got.status, got.body)
	}

	// Per-URL rate limit, checked before anything else.
	other := webhook.PathPrefix + strings.Repeat("B", 43)
	limited := 0
	for range 125 {
		if send(srv.URL, other, "text/plain", "", nil).status == 429 {
			limited++
		}
	}
	if limited != 5 {
		t.Fatalf("rate limit: %d of 125 refused, want 5", limited)
	}

	// Suspended workspaces and inactive workflows do not accept requests.
	p.Exec(ctx, `UPDATE workspaces SET suspended_at = now()`)
	if got := send(srv.URL, path, "application/json", `{}`, nil); got.status != 404 {
		t.Fatalf("suspended: %d", got.status)
	}
	p.Exec(ctx, `UPDATE workspaces SET suspended_at = NULL`)
	call("DELETE", "/api/v1/workflows/"+w.ID+"/activation", nil, 204, nil)
	if got := send(srv.URL, path, "application/json", `{}`, nil); got.status != 404 {
		t.Fatalf("deactivated: %d", got.status)
	}
	call("POST", "/api/v1/workflows/"+w.ID+"/activation/webhook-token", nil, 404, nil)

	// Migration 00027 rolls back and applies again.
	activation = polling.Activation{}
	call("PUT", "/api/v1/workflows/"+w.ID+"/activation", map[string]any{"version": 2}, 200, &activation)
	if err := database.MigrateTo(ctx, p, 26); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
}
