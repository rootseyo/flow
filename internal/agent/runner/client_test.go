//go:build linux || darwin

package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
)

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
	job := protocol.Assignment{Command: `pwd; echo "$BUILD_LABEL ${BRIGHTFLOW_AGENT_TOKEN_FILE:-hidden}"; echo oops >&2; exit 7`}

	refused := &client{workDir: dir}
	if got, output := refused.execute(t.Context(), job); got != -2 || output != "" {
		t.Fatalf("command ran without consent: %d %q", got, output)
	}

	allowed := &client{commands: true, workDir: dir}
	got, output := allowed.execute(t.Context(), job)
	resolved, _ := filepath.EvalSymlinks(dir)
	if got != 7 || !strings.Contains(output, "nightly hidden") || !strings.Contains(output, "oops") ||
		!strings.Contains(output, resolved) {
		t.Fatalf("unexpected command result: %d %q", got, output)
	}

	long := protocol.Assignment{Command: `i=0; while [ $i -lt 3000 ]; do echo "line $i"; i=$((i+1)); done`}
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
