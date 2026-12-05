package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/runner"
)

var version = "0.1.0-dev"

// exitRejected tells service managers not to restart an agent whose
// registration was revoked.
const exitRejected = 3

func main() {
	runner.Version = version
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "version" {
		fmt.Println("BrightFlow Agent", version)
		return
	}
	if len(args) > 1 {
		fmt.Fprintln(os.Stderr, "Usage: brightflow-agent [configuration.json]")
		os.Exit(2)
	}
	path := os.Getenv("BRIGHTFLOW_AGENT_CONFIG_FILE")
	if len(args) == 1 {
		path = args[0]
	}
	run := func(ctx context.Context) error { return runner.Run(ctx, path) }
	if runAsService(run) {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, runner.ErrRejected) {
			os.Exit(exitRejected)
		}
		os.Exit(1)
	}
}
