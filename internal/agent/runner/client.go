package runner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
)

const taskTimeout = 10 * time.Minute

// Version is reported to the master; the agent binary sets it at startup.
var Version = "0.1.0-dev"

// ErrRejected means the master no longer accepts the agent's credentials, for
// example after its registration was revoked. Restarting cannot help.
var ErrRejected = errors.New("agent credentials rejected by master")

type client struct {
	name, token, base string
	// key signs requests for agents enrolled with an install code; token is
	// used by static registries and connection files instead.
	key   ed25519.PrivateKey
	tasks map[string][]string
	// commands is the host operator's consent to run remote shell commands.
	commands bool
	// signers are the passkeys whose approval a command needs.
	signers []approval.Signer
	workDir string
	http    *http.Client
	runs    *seenRuns
}

func Run(ctx context.Context, configPath string) error {
	c, err := loadClient(configPath)
	if err != nil {
		return err
	}
	slog.Info("Agent started", "agent", c.name, "version", Version, "remote_commands", c.commands)
	heartbeatCtx, stopHeartbeat := context.WithCancel(ctx)
	defer stopHeartbeat()
	go func() {
		for heartbeatCtx.Err() == nil {
			_, _ = c.request(heartbeatCtx, "/heartbeat", nil, nil)
			wait(heartbeatCtx, 15*time.Second)
		}
	}()

	var disconnected bool
	for ctx.Err() == nil {
		var job protocol.Assignment
		status, err := c.request(ctx, "/claim", nil, &job)
		if status == http.StatusUnauthorized {
			return ErrRejected
		}
		if err == nil && status == http.StatusOK && validAssignment(job) {
			disconnected = false
			result, output := c.execute(ctx, job)
			c.report(protocol.Completion{ID: job.ID, Lease: job.Lease, Result: &result, Output: output})
			continue
		}
		delay := 3 * time.Second
		if err != nil || status != http.StatusNoContent {
			if !disconnected && ctx.Err() == nil {
				slog.Warn("Agent could not poll master", "http_status", status)
			}
			disconnected = true
			delay = 10 * time.Second
		} else {
			disconnected = false
		}
		wait(ctx, delay)
	}
	return nil
}

var validID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`).MatchString

func validAssignment(job protocol.Assignment) bool {
	work := (job.Command == "" && protocol.ValidName(job.Task)) || (job.Task == "" && protocol.ValidCommand(job.Command))
	return work && validID(job.ID) && validID(job.Lease)
}

func loadClient(path string) (*client, error) {
	var config struct {
		Name      string              `json:"name"`
		MasterURL string              `json:"masterUrl"`
		Token     string              `json:"token"`
		CAFile    string              `json:"caFile"`
		Tasks     map[string][]string `json:"tasks"`
		// AllowCommands lets workspace administrators run shell commands on
		// this host. Only the host operator can turn it on.
		AllowCommands bool   `json:"allowCommands"`
		WorkDir       string `json:"workDir"`
		// KeyFile is the agent's Ed25519 private key (PKCS #8 PEM), written
		// by "brightflow-agent enroll".
		KeyFile string `json:"keyFile"`
		// Signers are base64 SubjectPublicKeyInfo passkey keys; commands run
		// only with an approval from one of them.
		Signers []string `json:"signers"`
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &config) != nil {
			return nil, errors.New("invalid agent configuration file")
		}
	} else {
		config.Name = os.Getenv("BRIGHTFLOW_AGENT_NAME")
		config.MasterURL = os.Getenv("BRIGHTFLOW_AGENT_MASTER_URL")
		config.CAFile = os.Getenv("BRIGHTFLOW_AGENT_CA_FILE")
		config.AllowCommands = os.Getenv("BRIGHTFLOW_AGENT_ALLOW_COMMANDS") == "true"
		config.WorkDir = os.Getenv("BRIGHTFLOW_AGENT_WORK_DIR")
		data, err := os.ReadFile(os.Getenv("BRIGHTFLOW_AGENT_TOKEN_FILE"))
		if err != nil {
			return nil, errors.New("could not read agent token file")
		}
		config.Token = strings.TrimSpace(string(data))
		if tasksPath := os.Getenv("BRIGHTFLOW_AGENT_TASKS_FILE"); tasksPath != "" {
			data, err = os.ReadFile(tasksPath)
			if err != nil || json.Unmarshal(data, &config.Tasks) != nil || len(config.Tasks) == 0 {
				return nil, errors.New("invalid agent tasks file")
			}
		}
	}
	name, token, tasks := config.Name, config.Token, config.Tasks
	base, err := url.Parse(config.MasterURL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return nil, errors.New("agent master URL must be an HTTPS origin")
	}
	if !protocol.ValidName(name) {
		return nil, errors.New("invalid agent name")
	}
	var key ed25519.PrivateKey
	if config.KeyFile != "" {
		if token != "" {
			return nil, errors.New("agent configuration must have a key file or a token, not both")
		}
		if key, err = readKey(config.KeyFile); err != nil {
			return nil, err
		}
	} else if raw, err := hex.DecodeString(token); err != nil || len(raw) != 32 {
		return nil, errors.New("agent token must be 32 random bytes encoded as hex")
	}
	var signers []approval.Signer
	for _, value := range config.Signers {
		signer, err := approval.ParseSigner(value)
		if err != nil {
			return nil, errors.New("invalid command signer in agent configuration")
		}
		signers = append(signers, signer)
	}
	if len(tasks) == 0 {
		executable, err := os.Executable()
		if err != nil {
			return nil, errors.New("could not locate agent executable")
		}
		tasks = map[string][]string{"version-check": {executable, "version"}}
	}
	for task, args := range tasks {
		if !protocol.ValidName(task) || len(args) == 0 || !filepath.IsAbs(args[0]) {
			return nil, errors.New("agent tasks require a valid name and absolute executable path")
		}
	}
	workDir := config.WorkDir
	if workDir == "" {
		if workDir, err = os.UserHomeDir(); err != nil {
			workDir = os.TempDir()
		}
	}
	if config.AllowCommands {
		if info, err := os.Stat(workDir); err != nil || !info.IsDir() || !filepath.IsAbs(workDir) {
			return nil, errors.New("agent work directory must be an existing absolute directory")
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if config.CAFile != "" {
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, errors.New("could not read system certificates")
		}
		pem, err := os.ReadFile(config.CAFile)
		if err != nil || !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid agent CA certificate file")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &client{name: name, token: token, key: key, base: strings.TrimSuffix(base.String(), "/"), tasks: tasks,
		commands: config.AllowCommands, signers: signers, workDir: workDir, runs: loadSeenRuns(workDir),
		http: &http.Client{
			Timeout:       5 * time.Second,
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}}, nil
}

func (c *client) request(ctx context.Context, path string, body []byte, dst any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+protocol.Prefix+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	if c.key != nil {
		nonce := make([]byte, 16)
		_, _ = rand.Read(nonce)
		req.Header.Set("Authorization", protocol.Sign(c.key, http.MethodPost, protocol.Prefix+path, c.name, time.Now(), hex.EncodeToString(nonce), body))
	} else {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("X-BrightFlow-Agent", c.name)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-BrightFlow-Agent-OS", runtime.GOOS)
	req.Header.Set("X-BrightFlow-Agent-Arch", runtime.GOARCH)
	req.Header.Set(protocol.VersionHeader, Version)
	if c.commands {
		req.Header.Set(protocol.CommandsHeader, "enabled")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if dst != nil && resp.StatusCode == http.StatusOK {
		err = json.NewDecoder(io.LimitReader(resp.Body, 2*approval.MaxPayload+protocol.MaxCommand+4096)).Decode(dst)
	}
	return resp.StatusCode, err
}

func (c *client) report(result protocol.Completion) {
	// On shutdown give the result one bounded chance to reach the master too.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	body, _ := json.Marshal(result)
	for ctx.Err() == nil {
		status, err := c.request(ctx, "/complete", body, nil)
		if err == nil && status == http.StatusNoContent {
			return
		}
		if status >= 400 && status < 500 && status != http.StatusTooManyRequests {
			break
		}
		wait(ctx, 2*time.Second)
	}
	slog.Warn("Agent result could not be acknowledged")
}

// progressInterval is how often a running job reports new output.
var progressInterval = 2 * time.Second

// execute runs a configured task, or a shell command if this host allows it.
// It returns the exit code (or a negative agent status) and the output's end.
// While it runs, it reports new output and stops if the master cancels it.
func (c *client) execute(ctx context.Context, job protocol.Assignment) (int32, string) {
	var p process
	switch {
	case job.Command != "":
		if !c.commands {
			return -2, "Remote commands are not allowed on this host."
		}
		if reason := c.approved(job); reason != "" {
			slog.Warn("Agent refused a command", "reason", reason)
			return -2, reason
		}
		p = shellProcess(job.Command, c.workDir)
	case len(c.tasks[job.Task]) != 0:
		p = taskProcess(c.tasks[job.Task])
	default:
		return -2, ""
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	timed, cancel := context.WithTimeout(runCtx, taskTimeout)
	defer cancel()
	var output tail
	cancelled := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var reported int64
		for {
			wait(timed, progressInterval)
			if timed.Err() != nil {
				return
			}
			written := output.Written()
			var answer protocol.Progress
			if c.progress(timed, job, &output, &answer, written != reported) {
				reported = written
			}
			if answer.Cancel {
				close(cancelled)
				stop()
				return
			}
		}
	}()
	result := runCommand(timed, p, &output)
	cancel()
	<-done
	select {
	case <-cancelled:
		result = -4
	default:
	}
	return result, output.String()
}

// progress sends the output so far, or an empty output when it has not
// changed, which only asks whether to cancel. It reports whether the master
// accepted the report.
func (c *client) progress(ctx context.Context, job protocol.Assignment, output *tail, answer *protocol.Progress, changed bool) bool {
	report := protocol.Completion{ID: job.ID, Lease: job.Lease}
	if changed {
		report.Output = output.String()
	}
	body, _ := json.Marshal(report)
	status, err := c.request(ctx, "/progress", body, answer)
	return err == nil && status == http.StatusOK
}

// approved checks a command's passkey approval with the pinned signers and
// returns why it was refused, or "".
func (c *client) approved(job protocol.Assignment) string {
	if len(c.signers) == 0 {
		return "This agent has no command signers. Reinstall it with a command from the Agents page after registering a passkey."
	}
	var signed approval.Approval
	if len(job.Approval) == 0 || json.Unmarshal(job.Approval, &signed) != nil {
		return "The command has no passkey approval."
	}
	payload, _, err := approval.Verify(signed, c.base, c.signers)
	if err != nil {
		return "The command approval is not signed by a passkey this agent trusts."
	}
	var labels []string
	if job.Label != "" {
		labels = []string{job.Label}
	}
	if !payload.Covers(job.ID, c.name, labels, job.Command, time.Now()) {
		return "The approval does not cover this command on this agent, or it expired."
	}
	if payload.Type == approval.TypeRun && !c.runs.first(payload.ID, payload.Expires) {
		return "The approval was already used."
	}
	return ""
}

func wait(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
