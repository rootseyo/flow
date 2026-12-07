//go:build linux || darwin

package runner

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval/approvaltest"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
)

const testOrigin = "https://flow.example"

// approvedJob is a console command approved by key for the agent "runner".
func approvedJob(key approvaltest.Key, id, command string) protocol.Assignment {
	signed := key.Sign(testOrigin, approval.Payload{Version: 1, Type: approval.TypeRun, ID: id,
		Expires: time.Now().Add(5 * time.Minute), Steps: []approval.Step{{Agent: "runner", Command: command}}})
	data, _ := json.Marshal(signed)
	return protocol.Assignment{ID: id, Command: command, Approval: data}
}

func signerOf(t *testing.T, key approvaltest.Key) []approval.Signer {
	signer, err := approval.ParseSigner(key.Signer())
	if err != nil {
		t.Fatal(err)
	}
	return []approval.Signer{signer}
}

func TestAgentUsesLocalTaskAndCleanEnvironment(t *testing.T) {
	t.Setenv("BRIGHTFLOW_AGENT_TOKEN_FILE", "/private/token")
	marker := filepath.Join(t.TempDir(), "ran")
	c := &client{tasks: map[string][]string{
		"verify": {"/bin/sh", "-c", `test -z "$BRIGHTFLOW_AGENT_TOKEN_FILE" && printf '%s' "$1" > "$2"`, "verify", "fixed", marker},
	}}
	if got, _ := c.execute(t.Context(), protocol.Assignment{Task: "verify"}); got != 0 {
		t.Fatalf("task exit code: %d", got)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "fixed" {
		t.Fatalf("task did not use the configured arguments: %q, %v", data, err)
	}
	if got, _ := c.execute(t.Context(), protocol.Assignment{Task: "missing"}); got != -2 {
		t.Fatalf("unregistered task result: %d", got)
	}
}

func TestAgentRunsCommandsOnlyWithHostConsent(t *testing.T) {
	t.Setenv("BRIGHTFLOW_AGENT_TOKEN_FILE", "/private/token")
	t.Setenv("BUILD_LABEL", "nightly")
	dir := t.TempDir()
	key := approvaltest.NewKey()
	script := `pwd; echo "$BUILD_LABEL ${BRIGHTFLOW_AGENT_TOKEN_FILE:-hidden}"; echo oops >&2; exit 7`
	job := approvedJob(key, "run-1", script)

	refused := &client{name: "runner", base: testOrigin, workDir: dir, signers: signerOf(t, key), runs: loadSeenRuns(dir)}
	if got, output := refused.execute(t.Context(), job); got != -2 || strings.Contains(output, "nightly") {
		t.Fatalf("command ran without consent: %d %q", got, output)
	}

	allowed := &client{name: "runner", base: testOrigin, commands: true, workDir: dir, signers: signerOf(t, key), runs: loadSeenRuns(dir)}
	got, output := allowed.execute(t.Context(), job)
	resolved, _ := filepath.EvalSymlinks(dir)
	if got != 7 || !strings.Contains(output, "nightly hidden") || !strings.Contains(output, "oops") ||
		!strings.Contains(output, resolved) {
		t.Fatalf("unexpected command result: %d %q", got, output)
	}

	// An approval runs once, even after a restart.
	if got, output := (&client{name: "runner", base: testOrigin, commands: true, workDir: dir, signers: signerOf(t, key), runs: loadSeenRuns(dir)}).execute(t.Context(), job); got != -2 || !strings.Contains(output, "already used") {
		t.Fatalf("replayed approval: %d %q", got, output)
	}
	// Without an approval, from an untrusted passkey, for another command or
	// another agent, the agent refuses.
	stranger := approvaltest.NewKey()
	for name, bad := range map[string]protocol.Assignment{
		"unsigned":      {ID: "run-2", Command: "id"},
		"untrusted":     approvedJob(stranger, "run-3", "id"),
		"other command": func() protocol.Assignment { j := approvedJob(key, "run-4", "id"); j.Command = "rm -rf /tmp/x"; return j }(),
		"other run":     func() protocol.Assignment { j := approvedJob(key, "run-5", "id"); j.ID = "run-6"; return j }(),
	} {
		if got, output := allowed.execute(t.Context(), bad); got != -2 || output == "" {
			t.Fatalf("%s command was not refused: %d %q", name, got, output)
		}
	}
	other := &client{name: "other", base: testOrigin, commands: true, workDir: dir, signers: signerOf(t, key), runs: loadSeenRuns(dir)}
	if got, _ := other.execute(t.Context(), approvedJob(key, "run-7", "id")); got != -2 {
		t.Fatalf("approval for another agent accepted: %d", got)
	}
	if got, _ := (&client{name: "runner", base: testOrigin, commands: true, workDir: dir, runs: loadSeenRuns(dir)}).execute(t.Context(), approvedJob(key, "run-8", "id")); got != -2 {
		t.Fatal("agent without signers ran a command")
	}

	long := approvedJob(key, "run-9", `i=0; while [ $i -lt 3000 ]; do echo "line $i"; i=$((i+1)); done`)
	if got, output := allowed.execute(t.Context(), long); got != 0 || len(output) > protocol.MaxOutput ||
		!strings.HasSuffix(output, "line 2999\n") {
		t.Fatalf("long output was not trimmed to its end: %d %d", got, len(output))
	}
}

func TestCleanOutput(t *testing.T) {
	if got := protocol.CleanOutput([]byte("ok\x00\x1b[0m\xff\r\n")); got != "ok[0m�\r\n" {
		t.Fatalf("unexpected cleaned output: %q", got)
	}
}

func TestAgentReportsProgressAndStopsWhenCancelled(t *testing.T) {
	interval := progressInterval
	progressInterval = 50 * time.Millisecond
	t.Cleanup(func() { progressInterval = interval })
	var mu sync.Mutex
	var reports []string
	master := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report protocol.Completion
		if r.URL.Path != protocol.Prefix+"/progress" || json.NewDecoder(r.Body).Decode(&report) != nil || report.Result != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		reports = append(reports, report.Output)
		// Stop the command once its first output arrived.
		_ = json.NewEncoder(w).Encode(protocol.Progress{Cancel: strings.Contains(report.Output, "started")})
	}))
	defer master.Close()
	key := approvaltest.NewKey()
	c := &client{name: "runner", token: strings.Repeat("a", 64), base: master.URL, commands: true, workDir: t.TempDir(), http: master.Client(),
		signers: signerOf(t, key), runs: loadSeenRuns("")}
	signed := key.Sign(master.URL, approval.Payload{Version: 1, Type: approval.TypeRun, ID: "1",
		Expires: time.Now().Add(5 * time.Minute), Steps: []approval.Step{{Agent: "runner", Command: "echo started; sleep 30; echo finished"}}})
	data, _ := json.Marshal(signed)
	begin := time.Now()
	got, output := c.execute(t.Context(), protocol.Assignment{ID: "1", Lease: "2", Command: "echo started; sleep 30; echo finished", Approval: data})
	if got != -4 || output != "started\n" || time.Since(begin) > 10*time.Second {
		t.Fatalf("command was not stopped: %d %q after %s", got, output, time.Since(begin))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reports) == 0 || reports[len(reports)-1] != "started\n" {
		t.Fatalf("progress did not carry the output: %q", reports)
	}
	// Unchanged output is not sent again.
	for _, report := range reports[:len(reports)-1] {
		if report != "" {
			t.Fatalf("output sent before it changed or twice: %q", reports)
		}
	}
}

func TestAgentRunsWorkflowCommandsApprovedForItsNameOrLabel(t *testing.T) {
	key := approvaltest.NewKey()
	signed := key.Sign(testOrigin, approval.Payload{Version: 1, Type: approval.TypeWorkflow, Steps: []approval.Step{
		{Agent: "runner", Command: "echo named"},
		{Label: "build", Command: "echo labelled"},
	}})
	data, _ := json.Marshal(signed)
	c := &client{name: "runner", base: testOrigin, commands: true, workDir: t.TempDir(), signers: signerOf(t, key), runs: loadSeenRuns("")}
	for _, job := range []protocol.Assignment{
		{ID: "a", Command: "echo named", Approval: data},
		{ID: "b", Command: "echo labelled", Label: "build", Approval: data},
		// A published workflow runs its steps on every execution.
		{ID: "c", Command: "echo named", Approval: data},
	} {
		if got, output := c.execute(t.Context(), job); got != 0 || !strings.HasPrefix(output, strings.TrimPrefix(job.Command, "echo ")) {
			t.Fatalf("approved workflow step %s: %d %q", job.ID, got, output)
		}
	}
	for name, job := range map[string]protocol.Assignment{
		"other label":     {ID: "d", Command: "echo labelled", Label: "deploy", Approval: data},
		"label not named": {ID: "e", Command: "echo labelled", Approval: data},
		"unlisted":        {ID: "f", Command: "echo other", Approval: data},
	} {
		if got, _ := c.execute(t.Context(), job); got != -2 {
			t.Fatalf("%s step ran: %d", name, got)
		}
	}
}
