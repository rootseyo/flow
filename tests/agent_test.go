package tests

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval/approvaltest"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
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
		registry[entry.name] = map[string]any{"tokenSha256": hex.EncodeToString(hash[:]), "workspace": entry.workspace, "tasks": []string{"build"}, "labels": []string{"builders"}}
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

	// A workflow step can run a shell command on a host that allows it and
	// receives the command's output.
	consenting := func(path, body string, commands bool, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, agent.Prefix+path, strings.NewReader(body))
		req.Header.Set("X-BrightFlow-Agent", "runner")
		req.Header.Set("X-BrightFlow-Agent-OS", "linux")
		req.Header.Set("Authorization", "Bearer "+token)
		if commands {
			req.Header.Set("X-BrightFlow-Agent-Commands", "enabled")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s: got %d want %d", path, res.Code, want)
		}
		return res.Body.String()
	}
	command := workflow.ActionCall{ExecutionID: executionID, Workspace: owner.WorkspaceID, NodeID: "shell",
		Params: map[string]any{"agent": "runner", "command": "make test", "approval": map[string]any{"payload": `{"v":1}`, "signature": "c2ln"}}}
	consenting("/heartbeat", "", false, 204)
	if _, err := master.Perform(ctx, command); err == nil || err.Error() != "agent_commands_disabled" {
		t.Fatalf("a host without consent should refuse the step: %v", err)
	}
	consenting("/heartbeat", "", true, 204)
	_, err = master.Perform(ctx, command)
	pending(err)
	// The publisher's passkey approval travels to the agent, which verifies it.
	var claimed struct {
		ID, Lease, Command, Task string
		Approval                 map[string]string
	}
	if err := json.Unmarshal([]byte(consenting("/claim", "", true, 200)), &claimed); err != nil || claimed.Command != "make test" ||
		claimed.Task != "" || claimed.Approval["signature"] != "c2ln" {
		t.Fatalf("command assignment was invalid: %+v %v", claimed, err)
	}
	job = map[string]string{"id": claimed.ID, "lease": claimed.Lease}
	result, _ = json.Marshal(map[string]any{"id": job["id"], "lease": job["lease"], "result": 0, "output": "ok\n"})
	consenting("/complete", string(result), true, 204)
	if output, applied, err := master.Reconcile(ctx, command); err != nil || !applied ||
		output.(map[string]any)["output"] != "ok\n" || output.(map[string]any)["exitCode"] != 0 {
		t.Fatalf("unexpected command outcome: %v %v %v", output, applied, err)
	}

	// A step addressed to a label runs on any agent of the workspace that
	// carries it; a failure keeps the end of the output for the history.
	labelled := workflow.ActionCall{ExecutionID: executionID, Workspace: owner.WorkspaceID, NodeID: "labelled",
		Params: map[string]any{"label": "builders", "task": "build"}}
	for _, params := range []map[string]any{{"label": "nobody", "task": "build"}, {"label": "builders", "task": "build", "agent": "runner"}} {
		if _, err := master.Perform(ctx, workflow.ActionCall{ExecutionID: executionID, Workspace: owner.WorkspaceID, NodeID: "bad", Params: params}); err == nil || err.Error() != "agent_label_unavailable" {
			t.Fatalf("label %v: %v", params, err)
		}
	}
	_, err = master.Perform(ctx, labelled)
	pending(err)
	request("other", otherToken, "/claim", "", 204)
	if err := json.Unmarshal([]byte(request("runner", token, "/claim", "", 200)), &job); err != nil || job["task"] != "build" {
		t.Fatalf("label assignment was invalid: %v %v", job, err)
	}
	result, _ = json.Marshal(map[string]any{"id": job["id"], "lease": job["lease"], "result": 3, "output": "boom\n"})
	request("other", otherToken, "/complete", string(result), 409)
	request("runner", token, "/complete", string(result), 204)
	var failure *workflow.ActionError
	if _, _, err := master.Reconcile(ctx, labelled); !errors.As(err, &failure) || failure.Code != "agent_task_failed" ||
		failure.Detail.(map[string]any)["output"] != "boom\n" || failure.Detail.(map[string]any)["exitCode"] != 3 {
		t.Fatalf("unexpected label outcome: %v", err)
	}
	var claimant string
	if err := p.QueryRow(ctx, "SELECT agent FROM agent_jobs WHERE node_id = 'labelled'").Scan(&claimant); err != nil || claimant != "runner" {
		t.Fatalf("label job was not bound to its claimant: %q %v", claimant, err)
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
	// Commands need a passkey approval from a workspace signer.
	passkey := approvaltest.NewKey()
	signerBody := `{"name":"Test passkey","credentialId":"dGVzdA","publicKey":"` + passkey.Signer() + `"}`
	call("POST", "/api/v1/agents/signers", signerBody, other, "", 204)
	call("POST", "/api/v1/agents/signers", signerBody, admin, "", 204)
	call("POST", "/api/v1/agents/signers", signerBody, admin, "", 409)
	call("POST", "/api/v1/agents/signers", `{"name":"Bad","credentialId":"dGVzdA","publicKey":"bm90IGEga2V5"}`, admin, "", 422)
	var signers struct{ Items []agent.Signer }
	if err := json.Unmarshal([]byte(call("GET", "/api/v1/agents/signers", "", admin, "", 200)), &signers); err != nil ||
		len(signers.Items) != 1 || !signers.Items[0].Mine || signers.Items[0].PublicKey != passkey.Signer() {
		t.Fatalf("signers: %+v %v", signers, err)
	}
	approved := func(origin, name, command string) (string, string) {
		var raw [16]byte
		_, _ = rand.Read(raw[:])
		raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
		h := hex.EncodeToString(raw[:])
		id := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
		signed := passkey.Sign(origin, approval.Payload{Version: 1, Type: approval.TypeRun, ID: id,
			Expires: time.Now().Add(5 * time.Minute), Steps: []approval.Step{{Agent: name, Command: command}}})
		body, _ := json.Marshal(map[string]any{"approval": signed})
		return id, string(body)
	}
	run := func(name, command string) string {
		_, body := approved("https://example.com", name, command)
		return body
	}
	t.Run("native agent enrolls with its own key and runs an approved command over TLS", func(t *testing.T) {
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
		// Register "native" with only an install code, as the Agents page does.
		var raw [32]byte
		_, _ = rand.Read(raw[:])
		code := hex.EncodeToString(raw[:])
		codeHash := sha256.Sum256([]byte(code))
		registration, _ := json.Marshal(map[string]any{"name": "native", "codeHash": hex.EncodeToString(codeHash[:]), "tasks": []string{"version-check"}})
		call("POST", "/api/v1/agents", string(registration), admin, "", 204)
		defer call("DELETE", "/api/v1/agents/native", "", admin, "", 204)
		codeFile := filepath.Join(dir, "code")
		if err := os.WriteFile(codeFile, []byte(code), 0600); err != nil {
			t.Fatal(err)
		}
		config, key := filepath.Join(dir, "agent.json"), filepath.Join(dir, "agent.key")
		enroll := exec.CommandContext(ctx, binary, "enroll", "--url", tlsMaster.URL, "--name", "native", "--code-file", codeFile,
			"--config-out", config, "--key-out", key, "--key-path", key, "--work-dir", dir, "--ca-file", caFile,
			"--allow-commands", "--signer", passkey.Signer())
		if output, err := enroll.CombinedOutput(); err != nil {
			t.Fatalf("enroll: %v %s", err, output)
		}
		if data, _ := os.ReadFile(config); strings.Contains(string(data), "token") || !strings.Contains(string(data), "keyFile") {
			t.Fatalf("configuration should reference the key, not a token: %s", data)
		}
		runCtx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(runCtx, binary, config)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); _ = cmd.Wait() }()
		find := func() (agent.Status, bool) {
			for _, item := range inventory(admin) {
				if item.Name == "native" {
					return item, true
				}
			}
			return agent.Status{}, false
		}
		connected := false
		for runCtx.Err() == nil && !connected {
			item, _ := find()
			connected = item.Online && item.Commands && item.Platform == runtime.GOOS && item.Architecture == runtime.GOARCH
			time.Sleep(100 * time.Millisecond)
		}
		if !connected {
			t.Fatal("native agent did not connect with its key")
		}
		// The browser signs for the master origin the agent uses.
		shell := "echo from-agent; exit 4"
		if runtime.GOOS == "windows" {
			shell = "Write-Output from-agent; exit 4"
		}
		_, body := approved(tlsMaster.URL, "native", shell)
		call("POST", tlsMaster.URL+"/api/v1/agents/native/runs", body, admin, "", 202)
		for runCtx.Err() == nil {
			var response struct{ Items []agent.Run }
			if err := json.Unmarshal([]byte(call("GET", "/api/v1/agents/native/runs", "", admin, "", 200)), &response); err != nil {
				t.Fatal(err)
			}
			if run := response.Items[0]; run.State == "failed" {
				if run.ExitCode == nil || *run.ExitCode != 4 || !strings.Contains(run.Output, "from-agent") {
					t.Fatalf("unexpected native command result: %+v", run)
				}
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatal("native agent did not report the command result")
	})
	// Make the synthetic heartbeat deterministic if a native binary already
	// checked in on this platform.
	call("POST", "/api/agent/v1/heartbeat", "", "", token, 204)
	if items := inventory(admin); len(items) != 1 || !items[0].Online || items[0].Platform != "darwin" || items[0].Architecture != "arm64" {
		t.Fatalf("heartbeat did not update status: %+v", items)
	}
	t.Run("remote commands need host consent and return output", func(t *testing.T) {
		agentRequest := func(path, body string, commands bool, want int) string {
			t.Helper()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, agent.Prefix+path, strings.NewReader(body))
			req.Header.Set("X-BrightFlow-Agent", "runner")
			req.Header.Set("X-BrightFlow-Agent-OS", "linux")
			req.Header.Set("X-BrightFlow-Agent-Arch", "amd64")
			req.Header.Set("X-BrightFlow-Agent-Version", "1.2.3")
			req.Header.Set("Authorization", "Bearer "+token)
			if commands {
				req.Header.Set("X-BrightFlow-Agent-Commands", "enabled")
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != want {
				t.Fatalf("%s: got %d want %d", path, res.Code, want)
			}
			return res.Body.String()
		}
		call("POST", "/api/v1/agents/runner/runs", run("runner", "uname -a"), "", "", 401)
		call("POST", "/api/v1/agents/runner/runs", run("runner", "uname -a"), other, "", 404)
		// The last heartbeat did not include the host's consent.
		call("POST", "/api/v1/agents/runner/runs", run("runner", "uname -a"), admin, "", 409)
		agentRequest("/heartbeat", "", true, 204)
		if items := inventory(admin); len(items) != 1 || !items[0].Commands || items[0].Version != "1.2.3" {
			t.Fatalf("heartbeat did not report command consent: %+v", items)
		}
		// Approvals must be signed by a workspace signer, for this agent and
		// origin, and are used once.
		call("POST", "/api/v1/agents/runner/runs", `{"approval":{}}`, admin, "", 422)
		call("POST", "/api/v1/agents/runner/runs", run("other-agent", "uname -a"), admin, "", 422)
		_, foreign := approved("https://evil.example", "runner", "uname -a")
		call("POST", "/api/v1/agents/runner/runs", foreign, admin, "", 422)
		stranger := approvaltest.NewKey().Sign("https://example.com", approval.Payload{Version: 1, Type: approval.TypeRun,
			ID: "11111111-1111-4111-8111-111111111111", Expires: time.Now().Add(time.Minute), Steps: []approval.Step{{Agent: "runner", Command: "id"}}})
		strangerBody, _ := json.Marshal(map[string]any{"approval": stranger})
		call("POST", "/api/v1/agents/runner/runs", string(strangerBody), admin, "", 422)
		runID, command := approved("https://example.com", "runner", "uname -a")
		var queued struct{ ID string }
		if err := json.Unmarshal([]byte(call("POST", "/api/v1/agents/runner/runs", command, admin, "", 202)), &queued); err != nil || queued.ID != runID {
			t.Fatalf("run was not queued with its approved ID: %v", err)
		}
		call("POST", "/api/v1/agents/runner/runs", command, admin, "", 409)
		// An agent that does not send its consent cannot claim the command.
		agentRequest("/claim", "", false, 204)
		var assignment struct {
			ID, Command, Task, Lease string
			Approval                 approval.Approval
		}
		if err := json.Unmarshal([]byte(agentRequest("/claim", "", true, 200)), &assignment); err != nil ||
			assignment.Command != "uname -a" || assignment.ID != queued.ID || assignment.Task != "" || assignment.Approval.Signature == "" {
			t.Fatalf("unexpected assignment: %+v %v", assignment, err)
		}
		job := map[string]string{"id": assignment.ID, "lease": assignment.Lease}
		runs := func() []agent.Run {
			t.Helper()
			var response struct{ Items []agent.Run }
			if err := json.Unmarshal([]byte(call("GET", "/api/v1/agents/runner/runs", "", admin, "", 200)), &response); err != nil {
				t.Fatal(err)
			}
			return response.Items
		}
		// The native subtest may already have recorded a run; the newest comes first.
		if items := runs(); len(items) == 0 || items[0].State != "running" || items[0].Command != "uname -a" {
			t.Fatalf("claimed run should be running: %+v", items)
		}
		invalid, _ := json.Marshal(map[string]any{"id": job["id"], "lease": job["lease"], "result": 2, "output": "bad\x00"})
		// Output must be clean text; a NUL character is rejected.
		agentRequest("/complete", string(invalid), true, 400)
		result, _ := json.Marshal(map[string]any{"id": job["id"], "lease": job["lease"], "result": 2, "output": "Linux build\nmissing file\n"})
		agentRequest("/complete", string(result), true, 204)
		items := runs()
		if len(items) == 0 || items[0].ID != queued.ID || items[0].State != "failed" || items[0].ExitCode == nil || *items[0].ExitCode != 2 ||
			items[0].Output != "Linux build\nmissing file\n" || items[0].FinishedAt == nil || items[0].Workflow {
			t.Fatalf("unexpected finished run: %+v", items)
		}
		call("GET", "/api/v1/agents/runner/runs", "", other, "", 404)
	})
	t.Run("install scripts download with agent credentials", func(t *testing.T) {
		if body := call("GET", "/api/agent/v1/install.sh", "", "", "", 200); !strings.HasPrefix(body, "#!/bin/sh") {
			t.Fatal("install.sh was not served")
		}
		call("GET", "/api/agent/v1/install.ps1", "", "", "", 200)
		call("GET", "/api/agent/v1/download/brightflow-agent-windows-arm64.exe", "", "", "", 401)
		call("GET", "/api/agent/v1/download/brightflow-agent-windows-arm64.exe", "", admin, "", 401)
		if body := call("GET", "/api/agent/v1/download/brightflow-agent-windows-arm64.exe", "", "", token, 200); body != "test file" {
			t.Fatal("agent download returned unexpected content")
		}
		call("GET", "/api/agent/v1/download/agent.json", "", "", token, 404)
	})
	t.Run("running commands report progress and can be stopped", func(t *testing.T) {
		agentRequest := func(path, body string, want int) string {
			t.Helper()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, agent.Prefix+path, strings.NewReader(body))
			req.Header.Set("X-BrightFlow-Agent", "runner")
			req.Header.Set("X-BrightFlow-Agent-OS", "linux")
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-BrightFlow-Agent-Commands", "enabled")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != want {
				t.Fatalf("%s: got %d want %d (%s)", path, res.Code, want, res.Body.String())
			}
			return res.Body.String()
		}
		latest := func() agent.Run {
			t.Helper()
			var response struct{ Items []agent.Run }
			if err := json.Unmarshal([]byte(call("GET", "/api/v1/agents/runner/runs", "", admin, "", 200)), &response); err != nil || len(response.Items) == 0 {
				t.Fatalf("runs: %v", err)
			}
			return response.Items[0]
		}
		agentRequest("/heartbeat", "", 204)
		call("POST", "/api/v1/agents/runner/runs", run("runner", "sleep 600"), admin, "", 202)
		var job map[string]any
		if err := json.Unmarshal([]byte(agentRequest("/claim", "", 200)), &job); err != nil {
			t.Fatal(err)
		}
		progress := func(output string) string {
			body, _ := json.Marshal(map[string]any{"id": job["id"], "lease": job["lease"], "output": output})
			return agentRequest("/progress", string(body), 200)
		}
		if answer := progress("half way\n"); !strings.Contains(answer, `"cancel":false`) {
			t.Fatalf("unexpected progress answer %s", answer)
		}
		// An empty report only asks about cancellation and keeps the output.
		progress("")
		if run := latest(); run.State != "running" || run.Output != "half way\n" || run.RequestedBy == "" {
			t.Fatalf("running output was not visible: %+v", run)
		}
		jobID := job["id"].(string)
		call("POST", "/api/v1/agents/runner/runs/"+jobID+"/cancel", "", other, "", 404)
		call("POST", "/api/v1/agents/runner/runs/"+jobID+"/cancel", "", admin, "", 204)
		if run := latest(); run.State != "cancelling" {
			t.Fatalf("expected a pending stop: %+v", run)
		}
		if answer := progress(""); !strings.Contains(answer, `"cancel":true`) {
			t.Fatalf("agent was not told to stop: %s", answer)
		}
		done, _ := json.Marshal(map[string]any{"id": job["id"], "lease": job["lease"], "result": -4, "output": "half way\n"})
		agentRequest("/complete", string(done), 204)
		if run := latest(); run.State != "cancelled" || run.ExitCode != nil {
			t.Fatalf("expected a stopped run: %+v", run)
		}
		// Progress for a finished run is refused.
		body, _ := json.Marshal(map[string]any{"id": job["id"], "lease": job["lease"], "output": "late"})
		agentRequest("/progress", string(body), 409)
		call("POST", "/api/v1/agents/runner/runs/"+jobID+"/cancel", "", admin, "", 404)

		// A queued run stops at once and is never delivered.
		var queued struct{ ID string }
		_ = json.Unmarshal([]byte(call("POST", "/api/v1/agents/runner/runs", run("runner", "echo never"), admin, "", 202)), &queued)
		call("POST", "/api/v1/agents/runner/runs/"+queued.ID+"/cancel", "", admin, "", 204)
		if run := latest(); run.ID != queued.ID || run.State != "cancelled" {
			t.Fatalf("queued run was not stopped: %+v", run)
		}
		agentRequest("/claim", "", 204)

		var audited []string
		rows, err := p.Query(ctx, "SELECT action FROM audit_logs WHERE detail->>'agent' = 'runner' OR action = 'agent.signer_added' ORDER BY created_at, action")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var action string
			if err := rows.Scan(&action); err != nil {
				t.Fatal(err)
			}
			audited = append(audited, action)
		}
		for _, want := range []string{"agent.registered", "agent.command_run", "agent.run_cancelled", "agent.signer_added"} {
			if !slices.Contains(audited, want) {
				t.Fatalf("audit log lacks %s: %v", want, audited)
			}
		}
	})
	t.Run("labels", func(t *testing.T) {
		call("PUT", "/api/v1/agents/runner/labels", `{"labels":["linux","build"]}`, admin, "", 204)
		call("PUT", "/api/v1/agents/runner/labels", `{"labels":["Bad label"]}`, admin, "", 422)
		call("PUT", "/api/v1/agents/runner/labels", `{"labels":["linux"]}`, other, "", 404)
		if items := inventory(admin); len(items) != 1 || !slices.Equal(items[0].Labels, []string{"linux", "build"}) {
			t.Fatalf("labels were not saved: %+v", items)
		}
	})
	t.Run("tasks", func(t *testing.T) {
		before := inventory(admin)[0].Tasks
		call("PUT", "/api/v1/agents/runner/tasks", `{"tasks":[]}`, admin, "", 422)
		call("PUT", "/api/v1/agents/runner/tasks", `{"tasks":["Bad task"]}`, admin, "", 422)
		call("PUT", "/api/v1/agents/runner/tasks", `{"tasks":["build"]}`, other, "", 404)
		call("PUT", "/api/v1/agents/missing/tasks", `{"tasks":["build"]}`, admin, "", 404)
		call("PUT", "/api/v1/agents/runner/tasks", `{"tasks":["build","deploy-check"]}`, admin, "", 204)
		if items := inventory(admin); !slices.Equal(items[0].Tasks, []string{"build", "deploy-check"}) {
			t.Fatalf("tasks were not saved: %+v", items)
		}
		var audited int
		p.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action = 'agent.tasks_changed'`).Scan(&audited)
		if audited != 1 {
			t.Fatalf("tasks change audited %d times", audited)
		}
		call("PUT", "/api/v1/agents/runner/tasks", `{"tasks":["`+strings.Join(before, `","`)+`"]}`, admin, "", 204)
	})
	t.Run("enrollment codes work once and replace the credential", func(t *testing.T) {
		var random [32]byte
		_, _ = rand.Read(random[:])
		code := hex.EncodeToString(random[:])
		codeHash := sha256.Sum256([]byte(code))
		reissue := `{"codeHash":"` + hex.EncodeToString(codeHash[:]) + `"}`
		call("POST", "/api/v1/agents/runner/enrollment", reissue, other, "", 404)
		call("POST", "/api/v1/agents/runner/enrollment", `{"codeHash":"zz"}`, admin, "", 422)
		call("POST", "/api/v1/agents/runner/enrollment", reissue, admin, "", 204)
		if items := inventory(admin); !items[0].Enrolling {
			t.Fatalf("inventory should show the open code: %+v", items)
		}
		// The current credential keeps working until the code is used.
		call("POST", "/api/agent/v1/heartbeat", "", "", token, 204)
		// The install script downloads with the code before exchanging it.
		if body := call("GET", "/api/agent/v1/download/brightflow-agent-windows-arm64.exe", "", "", code, 200); body != "test file" {
			t.Fatal("download with an enrollment code failed")
		}
		call("POST", "/api/agent/v1/claim", "", "", code, 401)
		// The agent registers a public key it made; the private key stays on the host.
		public, private, _ := ed25519.GenerateKey(rand.Reader)
		enrollBody := `{"publicKey":"` + base64.StdEncoding.EncodeToString(public) + `"}`
		call("POST", "/api/agent/v1/enroll", `{"publicKey":"c2hvcnQ="}`, "", code, 400)
		var enrolled struct{ KeyID string }
		if err := json.Unmarshal([]byte(call("POST", "/api/agent/v1/enroll", enrollBody, "", code, 200)), &enrolled); err != nil ||
			enrolled.KeyID != protocol.KeyID(public) {
			t.Fatalf("enrollment returned no key ID: %v", err)
		}
		call("POST", "/api/agent/v1/enroll", enrollBody, "", code, 401)
		call("GET", "/api/agent/v1/download/brightflow-agent-windows-arm64.exe", "", "", code, 401)
		call("POST", "/api/agent/v1/heartbeat", "", "", token, 401)
		signed := func(method, path, body string, key ed25519.PrivateKey, when time.Time) *http.Request {
			req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
			req.Header.Set("X-BrightFlow-Agent", "runner")
			req.Header.Set("X-BrightFlow-Agent-OS", "linux")
			req.Header.Set("X-BrightFlow-Agent-Arch", "amd64")
			var nonce [16]byte
			_, _ = rand.Read(nonce[:])
			req.Header.Set("Authorization", protocol.Sign(key, method, path, "runner", when, hex.EncodeToString(nonce[:]), []byte(body)))
			return req
		}
		send := func(req *http.Request, want int) {
			t.Helper()
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != want {
				t.Fatalf("%s %s: got %d want %d", req.Method, req.URL.Path, res.Code, want)
			}
		}
		heartbeat := signed("POST", "/api/agent/v1/heartbeat", "", private, time.Now())
		replay := heartbeat.Clone(ctx)
		send(heartbeat, 204)
		// A captured request cannot be replayed, and only the enrolled key works.
		send(replay, 401)
		_, wrongKey, _ := ed25519.GenerateKey(rand.Reader)
		send(signed("POST", "/api/agent/v1/heartbeat", "", wrongKey, time.Now()), 401)
		send(signed("POST", "/api/agent/v1/heartbeat", "", private, time.Now().Add(-10*time.Minute)), 401)
		tampered := signed("POST", "/api/agent/v1/claim", "", private, time.Now())
		tampered.URL.Path = "/api/agent/v1/heartbeat"
		send(tampered, 401)
		send(signed("GET", "/api/agent/v1/download/brightflow-agent-windows-arm64.exe", "", private, time.Now()), 200)
		send(signed("POST", "/api/agent/v1/claim", "", private, time.Now()), 204)
		if items := inventory(admin); items[0].Enrolling || !items[0].Online {
			t.Fatalf("enrolled agent should be online without an open code: %+v", items)
		}
		// An expired code is refused.
		_, _ = rand.Read(random[:])
		code = hex.EncodeToString(random[:])
		codeHash = sha256.Sum256([]byte(code))
		call("POST", "/api/v1/agents/runner/enrollment", `{"codeHash":"`+hex.EncodeToString(codeHash[:])+`"}`, admin, "", 204)
		if _, err := p.Exec(ctx, "UPDATE agent_registrations SET enrollment_expires_at = clock_timestamp() WHERE name = 'runner'"); err != nil {
			t.Fatal(err)
		}
		call("POST", "/api/agent/v1/enroll", enrollBody, "", code, 401)
		call("GET", "/api/agent/v1/download/brightflow-agent-windows-arm64.exe", "", "", code, 401)
		// A registration may carry only a code until the first install.
		codeOnly, _ := json.Marshal(map[string]any{"name": "fresh", "codeHash": hex.EncodeToString(random[:]), "tasks": []string{"version-check"}, "labels": []string{"linux"}})
		call("POST", "/api/v1/agents", string(codeOnly), admin, "", 204)
		call("POST", "/api/v1/agents", `{"name":"none","tasks":["version-check"]}`, admin, "", 422)
		items := inventory(admin)
		if len(items) != 2 || items[0].Name != "fresh" || !items[0].Enrolling || items[0].Online || !slices.Equal(items[0].Labels, []string{"linux"}) {
			t.Fatalf("code-only registration: %+v", items)
		}
		call("POST", "/api/v1/agents/fresh/runs", run("fresh", "id"), admin, "", 409)
		call("DELETE", "/api/v1/agents/fresh", "", admin, "", 204)
	})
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
