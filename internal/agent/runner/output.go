package runner

import (
	"os"
	"strings"
	"sync"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
)

// process describes one command line the agent starts.
type process struct {
	args []string
	env  []string
	dir  string
}

// tail keeps the end of a command's combined output.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	// Keep some slack so cutting at a character boundary stays possible.
	if limit := 2 * protocol.MaxOutput; len(t.buf) > limit {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-limit:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return protocol.CleanOutput(t.buf)
}

// commandEnvironment passes the agent's environment to shell commands, except
// the agent's own settings, which may point at its credentials.
func commandEnvironment() []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "BRIGHTFLOW_") {
			env = append(env, entry)
		}
	}
	return env
}
