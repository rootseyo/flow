//go:build linux || darwin

package runner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAgentUsesLocalTaskAndCleanEnvironment(t *testing.T) {
	t.Setenv("BRIGHTFLOW_AGENT_TOKEN_FILE", "/private/token")
	marker := filepath.Join(t.TempDir(), "ran")
	c := &client{tasks: map[string][]string{
		"verify": {"/bin/sh", "-c", `test -z "$BRIGHTFLOW_AGENT_TOKEN_FILE" && printf '%s' "$1" > "$2"`, "verify", "fixed", marker},
	}}
	if got := c.execute(t.Context(), "verify"); got != 0 {
		t.Fatalf("task exit code: %d", got)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "fixed" {
		t.Fatalf("task did not use the configured arguments: %q, %v", data, err)
	}
	if got := c.execute(t.Context(), "/bin/sh"); got != -2 {
		t.Fatalf("unregistered command result: %d", got)
	}
}
