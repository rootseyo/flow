package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/notify"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
)

type recordingMailer struct {
	mu   sync.Mutex
	fail bool
	sent []sentMail
}

type sentMail struct{ to, subject, body string }

func (m *recordingMailer) Send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("mail server unavailable")
	}
	m.sent = append(m.sent, sentMail{to, subject, body})
	return nil
}

func (m *recordingMailer) take() []sentMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	sent := m.sent
	m.sent = nil
	return sent
}

// TestFailureNotifications covers the failure digest (ADR 0024): recipients,
// one digest per run, the cursor, retry after a mail failure, the setting and
// its audit entries, and no backlog after turning alerts back on.
func TestFailureNotifications(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	inserter, _ := queue.Inserter(p)
	store := auth.NewStore(p)
	password := rand.Text()
	if err := store.CreateAccount(ctx, "admin@example.test", password, "Engineering", "Asia/Seoul"); err != nil {
		t.Fatal(err)
	}
	session, _ := store.Login(ctx, "admin@example.test", password)
	var workspace string
	if err := p.QueryRow(ctx, `SELECT id FROM workspaces`).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	// Only verified, active Administrators receive alerts.
	for _, member := range []struct {
		email, role string
		verified    bool
	}{{"editor@example.test", "Editor", true}, {"pending@example.test", "Administrator", false}, {"second@example.test", "Administrator", true}} {
		var id string
		verified := "now()"
		if !member.verified {
			verified = "NULL"
		}
		if err := p.QueryRow(ctx, `INSERT INTO users(email, password_hash, email_verified_at) VALUES ($1, 'x', `+verified+`) RETURNING id`, member.email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Exec(ctx, `INSERT INTO workspace_members(workspace_id, user_id, role) VALUES ($1, $2, $3)`, workspace, id, member.role); err != nil {
			t.Fatal(err)
		}
	}

	srv := httptest.NewServer(server.New(store, web.Assets(), false, nil, workflow.New(p, inserter), polling.NewManager(p, nil, inserter)))
	defer srv.Close()
	worker, err := queue.New(p, queue.Config{Workers: 2, Workflows: true, RetryPolicy: fastRetry{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { stopWorker(t, worker) }()
	call := func(method, path string, body any, want int, out any) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			reader = bytes.NewReader(data)
		}
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, reader)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "brightflow_session", Value: session})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		if out != nil {
			json.Unmarshal(data, out)
		}
	}
	scalar := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// A transform that reads a missing key fails at run time.
	var w workflow.Workflow
	call("POST", "/api/v1/workflows", map[string]any{"name": "Broken sync", "definition": json.RawMessage(`{"schemaVersion": 1, "nodes": [
	  {"id": "start", "type": "core.trigger", "config": {}},
	  {"id": "read", "type": "core.transform", "config": {"expression": "input.missing.value"}}
	], "edges": [{"from": "start", "to": "read"}]}`)}, 201, &w)
	failures := 0
	fail := func(runs int) {
		t.Helper()
		for range runs {
			call("POST", "/api/v1/workflows/"+w.ID+"/versions/1/executions", map[string]any{"input": map[string]any{}}, 202, nil)
		}
		failures += runs
		for deadline := time.Now().Add(30 * time.Second); scalar(`SELECT count(*) FROM workflow_executions WHERE status = 'failed'`) < failures; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("executions did not fail")
			}
		}
	}

	mailer := &recordingMailer{}
	// A short settle delay makes the failures just recorded due.
	notifier := &notify.Notifier{Pool: p, Mailer: mailer, PublicURL: "https://app.example.test", Settle: time.Millisecond}
	run := func() (int, error) {
		time.Sleep(5 * time.Millisecond)
		return notifier.Run(ctx)
	}

	var settings struct {
		FailureEmail   bool       `json:"failureEmail"`
		EmailAvailable bool       `json:"emailAvailable"`
		LastSentAt     *time.Time `json:"lastSentAt"`
	}
	call("GET", "/api/v1/workspace/notifications", nil, 200, &settings)
	if !settings.FailureEmail || settings.EmailAvailable || settings.LastSentAt != nil {
		t.Fatalf("defaults: %+v", settings)
	}

	// Three failures make one digest per Administrator.
	fail(3)
	if sent, err := run(); err != nil || sent != 2 {
		t.Fatalf("first digest: sent %d, %v", sent, err)
	}
	mail := mailer.take()
	if len(mail) != 2 || mail[0].to != "admin@example.test" || mail[1].to != "second@example.test" {
		t.Fatalf("recipients: %+v", mail)
	}
	if !strings.Contains(mail[0].subject, "3 failed runs in Engineering") || strings.Count(mail[0].body, "https://app.example.test/executions/") != 3 ||
		!strings.Contains(mail[0].body, "Broken sync") || !strings.Contains(mail[0].body, "KST") {
		t.Fatalf("digest: %s\n%s", mail[0].subject, mail[0].body)
	}
	// Nothing new: nothing sent.
	if sent, err := run(); err != nil || sent != 0 {
		t.Fatalf("repeat: sent %d, %v", sent, err)
	}

	// A mail outage keeps the cursor; the next run reports the failure once.
	fail(1)
	mailer.fail = true
	if sent, err := run(); err == nil || sent != 0 {
		t.Fatalf("outage: sent %d, %v", sent, err)
	}
	mailer.fail = false
	if sent, err := run(); err != nil || sent != 2 {
		t.Fatalf("after outage: sent %d, %v", sent, err)
	}
	if mail = mailer.take(); !strings.Contains(mail[0].subject, "1 failed run in") {
		t.Fatalf("after outage: %+v", mail)
	}
	call("GET", "/api/v1/workspace/notifications", nil, 200, &settings)
	if settings.LastSentAt == nil {
		t.Fatal("lastSentAt not recorded")
	}

	// Turned off: nothing is sent. Turned back on: the failures from while it
	// was off are not reported.
	call("PUT", "/api/v1/workspace/notifications", map[string]any{"failureEmail": false}, 200, &settings)
	if settings.FailureEmail {
		t.Fatal("setting not saved")
	}
	fail(1)
	if sent, err := run(); err != nil || sent != 0 {
		t.Fatalf("while off: sent %d, %v", sent, err)
	}
	call("PUT", "/api/v1/workspace/notifications", map[string]any{"failureEmail": true}, 200, &settings)
	if sent, err := run(); err != nil || sent != 0 {
		t.Fatalf("backlog after re-enabling: sent %d, %v", sent, err)
	}
	fail(1)
	if sent, err := run(); err != nil || sent != 2 {
		t.Fatalf("after re-enabling: sent %d, %v", sent, err)
	}
	if n := scalar(`SELECT count(*) FROM audit_logs WHERE action LIKE 'notifications.failure_email_%'`); n != 2 {
		t.Fatalf("audit entries: %d", n)
	}
	call("PUT", "/api/v1/workspace/notifications", map[string]any{}, 400, nil)

	// A suspended workspace gets no alerts.
	mailer.take()
	p.Exec(ctx, `UPDATE workspaces SET suspended_at = now()`)
	p.Exec(ctx, `UPDATE workflow_executions SET finished_at = now() WHERE id = (SELECT id FROM workflow_executions ORDER BY created_at LIMIT 1)`)
	if sent, err := run(); err != nil || sent != 0 {
		t.Fatalf("suspended: sent %d, %v", sent, err)
	}
	p.Exec(ctx, `UPDATE workspaces SET suspended_at = NULL`)

	// Only Administrators change the setting.
	p.Exec(ctx, `UPDATE workspace_members SET role = 'Editor' WHERE user_id = (SELECT id FROM users WHERE email = 'admin@example.test')`)
	call("PUT", "/api/v1/workspace/notifications", map[string]any{"failureEmail": false}, 403, nil)
	call("GET", "/api/v1/workspace/notifications", nil, 200, &settings)
	if !settings.FailureEmail {
		t.Fatal("an Editor changed the setting")
	}
}
