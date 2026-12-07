package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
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
	if len(args) > 0 && args[0] == "enroll" {
		if err := enroll(args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "BrightFlow agent:", err)
			os.Exit(1)
		}
		return
	}
	if len(args) > 1 {
		fmt.Fprintln(os.Stderr, "Usage: brightflow-agent [configuration.json]\n       brightflow-agent enroll --url URL --name NAME --code-file FILE --config-out FILE --key-out FILE --key-path PATH [--work-dir DIR] [--allow-commands] [--signer KEY]...")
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

type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, ",") }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

// enroll creates this host's key and exchanges an install code for its
// registration. The install scripts run it; the code is read from a file so
// it does not appear in the process list.
func enroll(args []string) error {
	flags := flag.NewFlagSet("enroll", flag.ContinueOnError)
	var o runner.EnrollOptions
	var codeFile string
	var signers repeated
	flags.StringVar(&o.URL, "url", "", "master HTTPS origin")
	flags.StringVar(&o.Name, "name", "", "agent name")
	flags.StringVar(&codeFile, "code-file", "", "file holding the one-time install code")
	flags.StringVar(&o.ConfigOut, "config-out", "", "where to write the configuration")
	flags.StringVar(&o.KeyOut, "key-out", "", "where to write the private key")
	flags.StringVar(&o.KeyPath, "key-path", "", "absolute path the key is installed at")
	flags.StringVar(&o.WorkDir, "work-dir", "", "working directory for commands")
	flags.StringVar(&o.CAFile, "ca-file", "", "PEM root certificate of a private certificate authority")
	flags.BoolVar(&o.AllowCommands, "allow-commands", false, "allow approved remote commands")
	flags.Var(&signers, "signer", "passkey public key (base64 SubjectPublicKeyInfo) that may approve commands; repeatable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	code, err := os.ReadFile(codeFile)
	if err != nil {
		return errors.New("could not read --code-file")
	}
	o.Code = strings.TrimSpace(string(code))
	o.Signers = signers
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runner.Enroll(ctx, o)
}
