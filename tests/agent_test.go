package tests

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

func TestAgentDispatch(t *testing.T) {
	p, _ := cluster(t)
	ctx := t.Context()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(p)
	workspace := func(email string) auth.Identity {
		t.Helper()
		password := rand.Text()
		if err := store.CreateAccount(ctx, email, password, "Test", "UTC"); err != nil {
			t.Fatal(err)
		}
		session, err := store.Login(ctx, email, password)
		if err != nil {
			t.Fatal(err)
		}
		actor, err := store.Me(ctx, session)
		if err != nil {
			t.Fatal(err)
		}
		return actor
	}
	owner := workspace("agent-owner@example.test")
	other := workspace("agent-other@example.test")
	token := hex.EncodeToString([]byte(rand.Text() + rand.Text())[:32])
	otherToken := hex.EncodeToString([]byte(rand.Text() + rand.Text())[:32])
	registry := map[string]any{}
	for _, entry := range []struct{ name, token, workspace string }{
		{"runner", token, owner.WorkspaceID}, {"other", otherToken, other.WorkspaceID},
	} {
		hash := sha256.Sum256([]byte(entry.token))
		registry[entry.name] = map[string]any{"tokenSha256": hex.EncodeToString(hash[:]), "workspace": entry.workspace, "tasks": []string{"build"}}
	}
	path := filepath.Join(t.TempDir(), "registry.json")
	data, _ := json.Marshal(registry)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	master, err := agent.LoadMaster(p, path)
	if err != nil {
		t.Fatal(err)
	}
	handler := server.New(store, web.Assets(), true, nil, nil, nil, server.WithAgents(master))
	request := func(name, token, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, agent.Prefix+path, strings.NewReader(body))
		req.Header.Set("X-BrightFlow-Agent", name)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s as %s: got %d want %d", path, name, res.Code, want)
		}
		return res.Body.String()
	}
	var workflowID, executionID string
	if err := p.QueryRow(ctx, "INSERT INTO workflows (workspace_id, name) VALUES ($1, 'Agent') RETURNING id", owner.WorkspaceID).Scan(&workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, "INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, published_by) VALUES ($1, $2, 1, '{}', $3)", owner.WorkspaceID, workflowID, owner.UserID); err != nil {
		t.Fatal(err)
	}
	if err := p.QueryRow(ctx, "INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, status) VALUES (gen_random_uuid(), $1, $2, 1, $3, 1, '{}', 'running') RETURNING id", owner.WorkspaceID, workflowID, owner.UserID).Scan(&executionID); err != nil {
		t.Fatal(err)
	}

	call := workflow.ActionCall{ExecutionID: executionID, Workspace: owner.WorkspaceID, NodeID: "run", Params: map[string]any{"agent": "runner", "task": "build"}}
	wrongWorkspace := call
	wrongWorkspace.Workspace = other.WorkspaceID
	if _, err := master.Perform(ctx, wrongWorkspace); err == nil || err.Error() != "agent_task_unavailable" {
		t.Fatalf("cross-workspace dispatch: %v", err)
	}
	pending := func(err error) {
		t.Helper()
		var signal workflow.ActionPending
		if !errors.As(err, &signal) {
			t.Fatalf("expected a pending action, got %v", err)
		}
	}
	_, err = master.Perform(ctx, call)
	pending(err)
	request("runner", otherToken, "/claim", "", 401)
	request("other", otherToken, "/claim", "", 204)
	body := request("runner", token, "/claim", "", 200)
	// Repeating enqueue or polling after a lost claim response cannot deliver it again.
	_, err = master.Perform(ctx, call)
	pending(err)
	request("runner", token, "/claim", "", 204)
	var job map[string]string
	if err := json.Unmarshal([]byte(body), &job); err != nil || job["task"] != "build" {
		t.Fatalf("assignment was invalid: %v", err)
	}
	result, _ := json.Marshal(map[string]any{"id": job["id"], "lease": job["lease"], "result": 0})
	request("other", otherToken, "/complete", string(result), 409)
	request("runner", token, "/complete", string(result), 204)
	request("runner", token, "/complete", string(result), 204)
	if output, applied, err := master.Reconcile(ctx, call); err != nil || !applied || output.(map[string]any)["exitCode"] != 0 {
		t.Fatalf("unexpected agent job outcome: %v %v %v", output, applied, err)
	}
	call.NodeID = "lost"
	_, err = master.Perform(ctx, call)
	pending(err)
	request("runner", token, "/claim", "", 200)
	if _, err := p.Exec(context.Background(), "UPDATE agent_jobs SET expires_at = clock_timestamp() WHERE node_id = 'lost'"); err != nil {
		t.Fatal(err)
	}
	request("runner", token, "/claim", "", 204)
	if _, _, err := master.Reconcile(ctx, call); err == nil || err.Error() != "agent_outcome_unknown" {
		t.Fatalf("expected ambiguous result after lease expiry: %v", err)
	}
}

func TestManagedAgentEnrollment(t *testing.T) {
	p, _ := cluster(t)
	ctx := t.Context()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(p)
	login := func(email string) string {
		t.Helper()
		password := rand.Text()
		if err := store.CreateAccount(ctx, email, password, "Agent workspace", "UTC"); err != nil {
			t.Fatal(err)
		}
		session, err := store.Login(ctx, email, password)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	admin := login("agent-admin@example.test")
	other := login("agent-tenant@example.test")

	master, err := agent.LoadMaster(p, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := master.EnableEnrollment(); err != nil {
		t.Fatal(err)
	}
	downloads := t.TempDir()
	if err := os.WriteFile(filepath.Join(downloads, "brightflow-agent-windows-arm64.exe"), []byte("test file"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := server.New(store, web.Assets(), true, nil, nil, nil,
		server.WithAgents(master), server.WithAgentDownloads(downloads))
	call := func(method, path, body, session, token string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if session != "" {
			req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: session})
		}
		if token != "" {
			req.Header.Set("X-BrightFlow-Agent", "runner")
			req.Header.Set("X-BrightFlow-Agent-OS", "darwin")
			req.Header.Set("X-BrightFlow-Agent-Arch", "arm64")
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d want %d (%s)", method, path, res.Code, want, res.Body.String())
		}
		return res.Body.String()
	}
	inventory := func(session string) []agent.Status {
		t.Helper()
		body := call("GET", "/api/v1/agents", "", session, "", 200)
		var response struct{ Items []agent.Status }
		if err := json.Unmarshal([]byte(body), &response); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(body, "digest") || strings.Contains(body, "tokenHash") {
			t.Fatal("inventory leaked credential metadata")
		}
		return response.Items
	}
	registration := func() (string, string) {
		t.Helper()
		var random [32]byte
		if _, err := rand.Read(random[:]); err != nil {
			t.Fatal(err)
		}
		token := hex.EncodeToString(random[:])
		hash := sha256.Sum256([]byte(token))
		body, err := json.Marshal(map[string]any{"name": "runner", "tokenHash": hex.EncodeToString(hash[:]), "tasks": []string{"version-check"}})
		if err != nil {
			t.Fatal(err)
		}
		return token, string(body)
	}
	token, body := registration()
	call("POST", "/api/v1/agents", body, "", "", 401)
	call("POST", "/api/v1/agents", body, admin, "", 204)
	call("POST", "/api/v1/agents", body, admin, "", 409)
	if items := inventory(admin); len(items) != 1 || items[0].Online || items[0].LastSeen != nil {
		t.Fatalf("new registration should await first contact: %+v", items)
	}
	if items := inventory(other); len(items) != 0 {
		t.Fatal("workspace leaked agent registration")
	}
	t.Run("native agent heartbeats over TLS", func(t *testing.T) {
		name := "brightflow-agent-" + runtime.GOOS + "-" + runtime.GOARCH
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		binary := filepath.Join("..", "bin", "agent-downloads", name)
		if _, err := os.Stat(binary); err != nil {
			t.Skip("run make build to package the native agent")
		}
		tlsMaster := httptest.NewTLSServer(handler)
		defer tlsMaster.Close()
		dir := t.TempDir()
		caFile := filepath.Join(dir, "root.pem")
		certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsMaster.Certificate().Raw})
		if err := os.WriteFile(caFile, certificate, 0600); err != nil {
			t.Fatal(err)
		}
		config := filepath.Join(dir, "agent.json")
		data, err := json.Marshal(map[string]string{
			"name": "runner", "masterUrl": tlsMaster.URL, "token": token, "caFile": caFile,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config, data, 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, config)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); _ = cmd.Wait() }()
		for ctx.Err() == nil {
			items := inventory(admin)
			if len(items) == 1 && items[0].Online && items[0].Platform == runtime.GOOS && items[0].Architecture == runtime.GOARCH {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("native agent did not register a heartbeat")
	})
	// Make the synthetic heartbeat deterministic if a native binary already
	// checked in on this platform.
	call("POST", "/api/agent/v1/heartbeat", "", "", token, 204)
	if items := inventory(admin); len(items) != 1 || !items[0].Online || items[0].Platform != "darwin" || items[0].Architecture != "arm64" {
		t.Fatalf("heartbeat did not update status: %+v", items)
	}
	otherToken, body := registration()
	call("POST", "/api/v1/agents", body, other, "", 204)
	call("DELETE", "/api/v1/agents/runner", "", admin, "", 204)
	call("POST", "/api/agent/v1/heartbeat", "", "", token, 401)
	call("POST", "/api/agent/v1/heartbeat", "", "", otherToken, 204)
	if items := inventory(other); len(items) != 1 || !items[0].Online {
		t.Fatal("revocation affected another workspace")
	}
	call("GET", "/api/v1/agents/downloads/brightflow-agent-windows-arm64.exe", "", "", "", 401)
	call("GET", "/api/v1/agents/downloads/brightflow-agent-windows-arm64.exe", "", admin, "", 200)
	call("GET", "/api/v1/agents/downloads/db-password", "", admin, "", 404)
}
