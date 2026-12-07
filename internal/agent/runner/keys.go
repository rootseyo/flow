package runner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
)

func readKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("could not read agent key file")
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("invalid agent key file")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	private, ok := key.(ed25519.PrivateKey)
	if err != nil || !ok {
		return nil, errors.New("agent key must be an Ed25519 PKCS #8 key")
	}
	return private, nil
}

// EnrollOptions configures Enroll.
type EnrollOptions struct {
	URL, Name, Code string
	// ConfigOut and KeyOut are where the files are written; KeyPath is where
	// the configuration says the key will be installed.
	ConfigOut, KeyOut, KeyPath string
	WorkDir                    string
	AllowCommands              bool
	Signers                    []string
	CAFile                     string
}

// Enroll creates the agent's Ed25519 key on this host, exchanges the one-time
// install code for its registration at the master, and writes the key and the
// agent configuration. The private key never leaves the host.
func Enroll(ctx context.Context, o EnrollOptions) error {
	base, err := url.Parse(o.URL)
	if err != nil || base.Scheme != "https" || base.Host == "" || (base.Path != "" && base.Path != "/") {
		return errors.New("--url must be an HTTPS origin")
	}
	if !protocol.ValidName(o.Name) || len(o.Code) != 64 || o.KeyOut == "" || o.ConfigOut == "" || !filepath.IsAbs(o.KeyPath) {
		return errors.New("enroll needs --name, --code-file, --config-out, --key-out and an absolute --key-path")
	}
	for _, signer := range o.Signers {
		if _, err := approval.ParseSigner(signer); err != nil {
			return fmt.Errorf("invalid --signer %.12s...", signer)
		}
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if o.CAFile != "" {
		roots, err := x509.SystemCertPool()
		pemData, readErr := os.ReadFile(o.CAFile)
		if err != nil || readErr != nil || !roots.AppendCertsFromPEM(pemData) {
			return errors.New("invalid --ca-file")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	origin := strings.TrimSuffix(base.String(), "/")
	body, _ := json.Marshal(map[string]string{"publicKey": base64.StdEncoding.EncodeToString(public)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+protocol.Prefix+"/enroll", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-BrightFlow-Agent", o.Name)
	req.Header.Set("Authorization", "Bearer "+o.Code)
	client := &http.Client{Timeout: 30 * time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach %s: %w", origin, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return errors.New("the install code was not accepted; it works once, within an hour. Create a new install command on the Agents page")
	}
	if err := os.WriteFile(o.KeyOut, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded}), 0600); err != nil {
		return err
	}
	signers := o.Signers
	if signers == nil {
		signers = []string{}
	}
	config, _ := json.MarshalIndent(map[string]any{
		"name": o.Name, "masterUrl": origin, "keyFile": o.KeyPath, "allowCommands": o.AllowCommands,
		"workDir": o.WorkDir, "signers": signers, "caFile": o.CAFile,
	}, "", "  ")
	return os.WriteFile(o.ConfigOut, append(config, '\n'), 0600)
}

// seenRuns remembers console approvals already executed until they expire,
// so a master cannot replay one. It survives restarts in the work directory.
type seenRuns struct {
	mu   sync.Mutex
	path string
	runs map[string]time.Time
}

func loadSeenRuns(dir string) *seenRuns {
	s := &seenRuns{runs: map[string]time.Time{}}
	if dir != "" {
		s.path = filepath.Join(dir, ".brightflow-agent-runs.json")
		if data, err := os.ReadFile(s.path); err == nil {
			_ = json.Unmarshal(data, &s.runs)
		}
	}
	return s
}

// first records the run and reports whether it was not seen before.
func (s *seenRuns) first(id string, expires time.Time) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for run, until := range s.runs {
		if now.After(until) {
			delete(s.runs, run)
		}
	}
	if _, seen := s.runs[id]; seen {
		return false
	}
	s.runs[id] = expires
	if s.path != "" {
		data, _ := json.Marshal(s.runs)
		if err := os.WriteFile(s.path, data, 0600); err != nil {
			// Without a record a restart could allow a replay: refuse.
			delete(s.runs, id)
			return false
		}
	}
	return true
}
