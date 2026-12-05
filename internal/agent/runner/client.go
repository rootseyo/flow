package runner

import (
	"bytes"
	"context"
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

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
)

const taskTimeout = 10 * time.Minute

type client struct {
	name, token, base string
	tasks             map[string][]string
	http              *http.Client
}

func Run(ctx context.Context, configPath string) error {
	c, err := loadClient(configPath)
	if err != nil {
		return err
	}
	slog.Info("Agent started", "agent", c.name)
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
			return errors.New("agent credentials rejected by master")
		}
		if err == nil && status == http.StatusOK && validAssignment(job) {
			disconnected = false
			result := c.execute(ctx, job.Task)
			c.report(protocol.Completion{ID: job.ID, Lease: job.Lease, Result: &result})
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
	return protocol.ValidName(job.Task) && validID(job.ID) && validID(job.Lease)
}

func loadClient(path string) (*client, error) {
	var config struct {
		Name      string              `json:"name"`
		MasterURL string              `json:"masterUrl"`
		Token     string              `json:"token"`
		CAFile    string              `json:"caFile"`
		Tasks     map[string][]string `json:"tasks"`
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
	if raw, err := hex.DecodeString(token); err != nil || len(raw) != 32 {
		return nil, errors.New("agent token must be 32 random bytes encoded as hex")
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
	return &client{name: name, token: token, base: strings.TrimSuffix(base.String(), "/"), tasks: tasks,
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
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-BrightFlow-Agent", c.name)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-BrightFlow-Agent-OS", runtime.GOOS)
	req.Header.Set("X-BrightFlow-Agent-Arch", runtime.GOARCH)
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if dst != nil && resp.StatusCode == http.StatusOK {
		err = json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(dst)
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

func (c *client) execute(ctx context.Context, task string) int32 {
	args := c.tasks[task]
	if len(args) == 0 {
		return -2
	}
	ctx, cancel := context.WithTimeout(ctx, taskTimeout)
	defer cancel()
	return runCommand(ctx, args)
}

func wait(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
