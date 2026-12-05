package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/runner"
)

var version = "0.1.0-dev"

func main() {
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runner.Run(ctx, path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
