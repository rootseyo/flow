package tests

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/privacy"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

// mockReports plays Atlassian's token endpoint and personal data reporting API.
type mockReports struct {
	t        *testing.T
	mu       sync.Mutex
	statuses map[string]string // account -> closed or updated
	refuse   []refusal         // consumed one per request
	badID    string            // answered with 400 while present
	cycle    string
	revoked  string                 // refresh token that no longer works
	reports  []map[string]time.Time // accepted reports
	tokens   []string               // Authorization of every request
	issued   int
}

type refusal struct {
	code       int
	retryAfter string
}

var reportedID = regexp.MustCompile(`^[A-Za-z0-9:-]{1,128}$`)

func (m *mockReports) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.Header.Get("X-Test-Host") + r.URL.Path {
	case "POST auth.atlassian.com/oauth/token":
		var grant map[string]string
		_ = json.Unmarshal(body, &grant)
		if grant["refresh_token"] == m.revoked {
			w.WriteHeader(403)
			return
		}
		m.issued++
		fmt.Fprintf(w, `{"access_token":"%s-%d","refresh_token":"%s","token_type":"Bearer","expires_in":3600}`, grant["refresh_token"], m.issued, grant["refresh_token"])
	case "POST api.atlassian.com/app/report-accounts/":
		m.tokens = append(m.tokens, r.Header.Get("Authorization"))
		if r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" {
			m.t.Error("the report must be a JSON body without query")
		}
		if len(m.refuse) > 0 {
			next := m.refuse[0]
			m.refuse = m.refuse[1:]
			if next.retryAfter != "" {
				w.Header().Set("Retry-After", next.retryAfter)
			}
			w.WriteHeader(next.code)
			io.WriteString(w, `{"errorType":"test","errorMessage":"refused"}`)
			return
		}
		var report struct {
			Accounts []struct {
				AccountID string `json:"accountId"`
				UpdatedAt string `json:"updatedAt"`
			} `json:"accounts"`
		}
		if json.Unmarshal(body, &report) != nil || len(report.Accounts) == 0 || len(report.Accounts) > 90 {
			m.t.Errorf("bad report with %d accounts", len(report.Accounts))
		}
		accepted := map[string]time.Time{}
		answer := []map[string]string{}
		for _, account := range report.Accounts {
			at, err := time.Parse(time.RFC3339, account.UpdatedAt)
			if err != nil || !reportedID.MatchString(account.AccountID) || account.AccountID == "unknown" {
				m.t.Errorf("bad account %+v", account)
			}
			if account.AccountID == m.badID {
				w.WriteHeader(400)
				io.WriteString(w, `{"errorType":"invalid"}`)
				return
			}
			accepted[account.AccountID] = at
			if status := m.statuses[account.AccountID]; status != "" {
				answer = append(answer, map[string]string{"accountId": account.AccountID, "status": status})
			}
		}
		m.reports = append(m.reports, accepted)
		if m.cycle != "" {
			w.Header().Set("Cycle-Period", m.cycle)
		}
		if len(answer) == 0 {
			w.WriteHeader(204)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"accounts": answer})
	default:
		m.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
	}
}

// take returns the accepted reports since the last call.
func (m *mockReports) take() []map[string]time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	reports := m.reports
	m.reports, m.tokens = nil, nil
	return reports
}

// TestPersonalDataReporting covers Atlassian's personal data reporting API (ADR 0033).
func TestPersonalDataReporting(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := p.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	text := func(sql string, args ...any) (value string) {
		t.Helper()
		if err := p.QueryRow(ctx, sql, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	mock := &mockReports{t: t, statuses: map[string]string{}}
	upstream := httptest.NewTLSServer(mock)
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	client := jira.NewClient(transportFunc(func(req *http.Request) (*http.Response, error) {
		copy := req.Clone(req.Context())
		copy.Header.Set("X-Test-Host", req.URL.Hostname())
		copy.URL.Host = target.Host
		return upstream.Client().Transport.RoundTrip(copy)
	}))
	var rawKey [32]byte
	rand.Read(rawKey[:])
	key, _ := credential.New(base64.StdEncoding.EncodeToString(rawKey[:]))
	connections := connection.New(p, key, client)
	connections.Atlassian = &connection.AtlassianApp{ClientID: cloudClientID, ClientSecret: cloudClientSecret}
	reporter := &privacy.Reporter{Pool: p, API: connections}

	if err := auth.NewStore(p).CreateAccount(ctx, "privacy@example.test", rand.Text(), "Privacy", "UTC"); err != nil {
		t.Fatal(err)
	}
	user := text(`SELECT id::text FROM users`)
	workspace := text(`SELECT workspace_id::text FROM workspace_members`)
	connect := func(name, authType, clientID, refresh string) string {
		t.Helper()
		id := text(`INSERT INTO connections (workspace_id, name, connector, auth_type, site, cloud_id, client_id, status) VALUES ($1, $2, 'jira', $3, 'https://acme.atlassian.net', $4, $5, 'CONNECTED') RETURNING id::text`,
			workspace, name, authType, mockCloud, clientID)
		exec(`INSERT INTO credentials (connection_id, key_version, ciphertext) VALUES ($1, $2, $3)`, id, credential.Version, key.Seal(workspace, id, `{"refreshToken":"`+refresh+`"}`))
		return id
	}
	flow := text(`INSERT INTO workflows (workspace_id, name, latest_version) VALUES ($1, 'Flow', 1) RETURNING id::text`, workspace)
	exec(`INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, published_by) VALUES ($1, $2, 1, '{"schemaVersion":1,"nodes":[],"edges":[]}', $3)`, workspace, flow, user)

	const day = 24 * time.Hour
	now := time.Now().UTC().Truncate(time.Second)
	person := func(id, name string) string {
		return fmt.Sprintf(`{"accountId":%q,"displayName":%q,"emailAddress":"%s@example.test"}`, id, name, strings.ToLower(strings.Fields(name)[0]))
	}
	issue := func(assignee string) string {
		return `{"id":"1","key":"DEV-1","fields":{"summary":"Broken login","assignee":` + assignee + `}}`
	}
	event := func(source, payload string, at time.Time) {
		t.Helper()
		exec(`INSERT INTO normalized_events (workspace_id, connector, source, type, occurred_at, received_at, deduplication_key, payload, changes)
			VALUES ($1, $2, $3, 'test', $4, $4, gen_random_uuid()::text, $5, $6)`, workspace, source, map[string]string{"jira": "polling", "webhook": "webhook"}[source], at, payload,
			`[{"fieldId":"assignee","from":null,"to":`+strings.TrimSuffix(strings.SplitN(payload, `"assignee":`, 2)[1], "}}")+`}]`)
	}
	job := 0
	run := func(status, input, output string, at time.Time) string {
		t.Helper()
		job++
		id := text(`INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, status, created_at)
			VALUES (gen_random_uuid(), $1, $2, 1, $3, $4, $5, $6, $7) RETURNING id::text`, workspace, flow, user, job, input, status, at)
		exec(`INSERT INTO workflow_node_executions (execution_id, position, node_id, status, output, finished_at) VALUES ($1, 1, 'step', 'succeeded', $2, $3), ($1, 2, 'none', 'skipped', NULL, $3)`, id, output, at)
		return id
	}
	jiraInput := func(payload string) string {
		return `{"id":"` + rand.Text() + `","connector":"jira","payload":` + payload + `}`
	}
	// everything returns all stored text that could hold personal data.
	everything := func() string {
		return text(`SELECT concat_ws(' ',
			(SELECT string_agg(payload::text || changes::text, ' ') FROM normalized_events WHERE connector = 'jira'),
			(SELECT string_agg(fields::text, ' ') FROM resource_snapshots),
			(SELECT string_agg(input::text, ' ') FROM workflow_executions),
			(SELECT string_agg(output::text, ' ') FROM workflow_node_executions),
			(SELECT string_agg(request::text || coalesce(response::text, ''), ' ') FROM workflow_action_attempts),
			(SELECT string_agg(title || message, ' ') FROM workflow_approvals),
			(SELECT string_agg(prompt || response, ' ') FROM ai_agent_calls))`)
	}
	pass := func() {
		t.Helper()
		if err := reporter.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	due := func() { exec(`UPDATE atlassian_account_reports SET next_report_at = now() - interval '1 second'`) }

	const (
		kim  = "5b10ac8d82e05b22cc7d4ef5"
		lee  = "557058:f58131cb-b67d-43c7-b30d-6b58d40bd077"
		park = "712020:0a5e9b0c-3f1d-4f8e-9a43-0c5b6f1a2d3e"
	)
	event("jira", issue(person(kim, "Kim Minji")), now.Add(-3*day))
	event("jira", issue(person(lee, "Lee Jisoo")), now.Add(-2*day))
	event("jira", issue(`{"accountId":"unknown","displayName":"Someone"}`), now.Add(-2*day))
	// Not from Atlassian: another system's account must not be sent to it.
	event("webhook", issue(`{"accountId":"customer-bank-account","displayName":"Payer"}`), now.Add(-2*day))
	run("succeeded", `{"accountId":"customer-bank-account-2"}`, `{"accountId":"customer-bank-account-3"}`, now)
	// The editor's example event holds placeholders.
	run("succeeded", `{"id":"00000000-0000-4000-8000-000000000001","connector":"jira","payload":{"accountId":"placeholder-account"}}`, `{}`, now)
	finished := run("succeeded", jiraInput(issue(person(kim, "Kim Minji"))), `{"note":"For Kim Minji","who":"`+kim+`","count":3}`, now.Add(-day))
	exec(`INSERT INTO workflow_action_attempts (execution_id, position, node_id, idempotency_key, state, request, response) VALUES ($1, 1, 'step', 'a', 'succeeded', '{"text":"Hello Kim Minji"}', NULL)`, finished)
	exec(`INSERT INTO workflow_approvals (workspace_id, execution_id, node_id, title, message, allow_requester, expires_at) VALUES ($1, $2, 'ask', 'Access for Kim Minji', 'Approve?', false, now())`, workspace, finished)
	agent := text(`INSERT INTO ai_agents (id, workspace_id, name, provider, model, key_ciphertext, key_version, key_hint) VALUES (gen_random_uuid(), $1, 'AI', 'anthropic', 'm', '', 1, '') RETURNING id::text`, workspace)
	exec(`INSERT INTO ai_agent_calls (workspace_id, ai_agent_id, source, execution_id, model, prompt, response, status) VALUES ($1, $2, 'workflow', $3, 'm', 'Write to Kim Minji', 'Dear kim@example.test', 'succeeded')`, workspace, agent, finished)
	waiting := run("running", jiraInput(issue(person(kim, "Kim Minji"))), `{"who":"Kim Minji"}`, now.Add(-day))
	run("succeeded", `{}`, `{"issues":[{"key":"DEV-9","assignee":"Park Jun","assigneeAccountId":"`+park+`"}]}`, now.Add(-4*day))

	t.Run("no connection", func(t *testing.T) {
		// Service accounts and Data Center cannot sign a report.
		connect("Service account", "oauth_client_credentials", "client-id", "x")
		connect("Data Center", "oauth_authorization_code", dcClientID, "x")
		pass()
		if len(mock.take()) != 0 || text(`SELECT count(*)::text FROM atlassian_account_reports`) != "0" {
			t.Fatal("reported without a 3LO connection")
		}
	})
	first := connect("First", "oauth_authorization_code", "", "first")
	owner := connect("Owner", "oauth_authorization_code", "", "owner")
	stream := text(`INSERT INTO polling_streams (workspace_id, connection_id, scope_jql, interval_seconds, started_at, next_poll_at) VALUES ($1, $2, 'project = DEV', 60, now(), now()) RETURNING id::text`, workspace, first)
	exec(`INSERT INTO resource_snapshots (stream_id, resource_id, resource_key, updated_at, fields, retrieved_at) VALUES ($1, '1', 'DEV-1', $2, $3, $4)`, stream, now.Add(-9*day),
		`{"summary":"Broken login","status":{"id":"1","name":"To Do"},"assignee":`+person(kim, "Kim Minji")+`,"reporter":`+person(lee, "Lee Jisoo")+`}`, now.Add(-5*day))

	t.Run("report", func(t *testing.T) {
		pass()
		reports := mock.take()
		if len(reports) != 1 || len(reports[0]) != 3 {
			t.Fatalf("%v", reports)
		}
		// The oldest read counts, not the issue's update time.
		for id, want := range map[string]time.Time{kim: now.Add(-5 * day), lee: now.Add(-5 * day), park: now.Add(-4 * day)} {
			if !reports[0][id].Equal(want) {
				t.Errorf("%s: %v, want %v", id, reports[0][id], want)
			}
		}
		if text(`SELECT string_agg(DISTINCT state, ',') || ' ' || bool_and(next_report_at - reported_at = interval '7 days')::text FROM atlassian_account_reports`) != "active true" {
			t.Fatal("state after a report without requests")
		}
		// Not again before the cycle period has passed.
		pass()
		if len(mock.take()) != 0 {
			t.Fatal("reported twice within a cycle")
		}
	})

	t.Run("cycle period", func(t *testing.T) {
		due()
		mock.cycle = "14"
		pass()
		mock.cycle = ""
		mock.take()
		if text(`SELECT bool_and(next_report_at - reported_at = interval '14 days')::text FROM atlassian_account_reports`) != "true" {
			t.Fatal("Cycle-Period was ignored")
		}
	})

	t.Run("updated", func(t *testing.T) {
		due()
		mock.statuses = map[string]string{lee: "updated"}
		pass()
		if len(mock.take()) != 1 {
			t.Fatal("no report")
		}
		if left := everything(); strings.Contains(left, lee) || strings.Contains(left, "Lee Jisoo") || strings.Contains(left, "lee@") || !strings.Contains(left, kim) || !strings.Contains(left, "Park Jun") {
			t.Fatalf("after updated: %s", left)
		}
		// Atlassian allows reading the data again; the new copy stays and is reported in the next cycle.
		mock.statuses = map[string]string{}
		event("jira", issue(person(lee, "Lee Renamed")), time.Now().Add(time.Second))
		pass()
		if len(mock.take()) != 0 || !strings.Contains(everything(), "Lee Renamed") {
			t.Fatal("new data after an update request")
		}
		due()
		pass()
		if reports := mock.take(); len(reports) != 1 || !reports[0][lee].After(now) {
			t.Fatalf("%v", reports)
		}
	})

	t.Run("closed", func(t *testing.T) {
		due()
		mock.statuses = map[string]string{kim: "closed"}
		pass()
		if len(mock.take()) != 1 {
			t.Fatal("no report")
		}
		// Everything of the finished run is erased together, the rest of it stays.
		if got := text(`SELECT concat_ws('|', (SELECT output::text FROM workflow_node_executions WHERE execution_id = $1 AND position = 1), (SELECT request::text FROM workflow_action_attempts WHERE execution_id = $1),
			(SELECT title FROM workflow_approvals WHERE execution_id = $1), (SELECT prompt || '/' || response FROM ai_agent_calls WHERE execution_id = $1),
			(SELECT (input#>>'{payload,fields,summary}') || (input#>>'{payload,fields,assignee,displayName}') FROM workflow_executions WHERE id = $1))`, finished); got !=
			`{"count":3,"note":"For ","who":""}|{"text":"Hello "}|Access for |Write to /Dear |Broken login` {
			t.Fatal(got)
		}
		if text(`SELECT string_agg(key, ',' ORDER BY key) FROM resource_snapshots, jsonb_object_keys(fields) key`) != "status,summary" {
			t.Fatal("snapshot fields")
		}
		// An unfinished run keeps its values until it ends; the ID is not reported again.
		if !strings.Contains(text(`SELECT input::text FROM workflow_executions WHERE id = $1`, waiting), kim) {
			t.Fatal("a running workflow lost its input")
		}
		due()
		exec(`UPDATE workflow_executions SET status = 'succeeded' WHERE id = $1`, waiting)
		// The poller may read a closed account again: erased without another report.
		event("jira", issue(person(kim, "Former user")), time.Now())
		pass()
		for _, report := range mock.take() {
			if _, again := report[kim]; again {
				t.Fatal("a closed account was reported again")
			}
		}
		if left := everything(); strings.Contains(left, kim) || strings.Contains(left, "Kim Minji") || strings.Contains(left, "Former user") {
			t.Fatalf("after closed: %s", left)
		}
		if text(`SELECT count(*)::text FROM atlassian_account_reports WHERE state = 'closed'`) != "1" ||
			strings.Contains(text(`SELECT string_agg(r::text, ' ') FROM atlassian_account_reports r`), kim) {
			t.Fatal("the closed account must be kept as a hash only")
		}
	})

	t.Run("erasure is not a change", func(t *testing.T) {
		var stored []byte
		if err := p.QueryRow(ctx, `SELECT fields::text::bytea FROM resource_snapshots`).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		previous := connector.Resource{ID: "1", Key: "DEV-1", UpdatedAt: now.Add(-9 * day), Fields: map[string]json.RawMessage{}}
		if err := json.Unmarshal(stored, &previous.Fields); err != nil {
			t.Fatal(err)
		}
		current := previous
		current.UpdatedAt = now
		current.Fields = map[string]json.RawMessage{"summary": json.RawMessage(`"New title"`), "status": previous.Fields["status"], "assignee": json.RawMessage(person(kim, "Former user"))}
		events := jira.Normalizer{Tenant: "t"}.Normalize(&previous, &current, now.Add(-10*day))
		if len(events) != 1 || len(events[0].Changes) != 1 || events[0].Changes[0].FieldID != "summary" {
			t.Fatalf("%+v", events)
		}
	})

	t.Run("interrupted erasure", func(t *testing.T) {
		// The answer was saved but the process stopped before erasing.
		exec(`UPDATE atlassian_account_reports SET state = 'updated', reported_at = now(), next_report_at = now() + interval '7 days' WHERE state = 'active'`)
		pass()
		if len(mock.take()) != 0 || strings.Contains(everything(), "Park Jun") {
			t.Fatal("the erasure was not continued")
		}
	})

	t.Run("batches and refusals", func(t *testing.T) {
		exec(`DELETE FROM atlassian_account_reports`)
		mock.statuses = map[string]string{}
		var people []string
		for i := range 200 {
			people = append(people, person(fmt.Sprintf("70121:%032d", i), "Person "+fmt.Sprint(i)))
		}
		exec(`INSERT INTO resource_snapshots (stream_id, resource_id, resource_key, updated_at, fields) VALUES ($1, '2', 'DEV-2', now(), $2)`, stream, `{"customfield_1":[`+strings.Join(people, ",")+`]}`)
		count := func(reports []map[string]time.Time) (total int) {
			for _, report := range reports {
				total += len(report)
			}
			return total
		}
		mock.refuse = []refusal{{code: 500}}
		var failed *connection.ReportError
		if err := reporter.Run(ctx); !errors.As(err, &failed) || failed.Status != 500 || len(mock.take()) != 0 {
			t.Fatalf("500: %v", err)
		}
		mock.badID = "70121:" + fmt.Sprintf("%032d", 42)
		pass()
		reports := mock.take()
		seen := map[string]int{}
		for _, report := range reports {
			for id := range report {
				seen[id]++
			}
		}
		if len(seen) < 199 || seen[mock.badID] != 0 || count(reports) != len(seen) {
			t.Fatalf("%d accounts, %d reported", len(seen), count(reports))
		}
		// The rejected account waits for the next cycle as well.
		pass()
		if len(mock.take()) != 0 {
			t.Fatal("repeated a rejected report")
		}
		mock.badID = ""
	})

	t.Run("resume after a failed batch", func(t *testing.T) {
		due()
		fail := &failingAPI{API: connections, allow: 1}
		if err := (&privacy.Reporter{Pool: p, API: fail}).Run(ctx); err == nil {
			t.Fatal("the failure was hidden")
		}
		before := mock.take()
		pass()
		after := mock.take()
		if len(before) != 1 || len(before[0]) != 90 || len(after) == 0 {
			t.Fatalf("%d then %d reports", len(before), len(after))
		}
		for _, report := range after {
			for id := range report {
				if _, twice := before[0][id]; twice {
					t.Fatal("reported again after the interruption")
				}
			}
		}
	})

	t.Run("tokens", func(t *testing.T) {
		exec(`DELETE FROM resource_snapshots WHERE resource_id = '2'`)
		authorization := func() []string {
			t.Helper()
			due()
			pass()
			mock.mu.Lock()
			used := mock.tokens
			mock.mu.Unlock()
			if len(mock.take()) != 1 {
				t.Fatal("expected one accepted report")
			}
			return used
		}
		if used := authorization(); len(used) != 1 || !strings.HasPrefix(used[0], "Bearer first-") {
			t.Fatalf("%v", used)
		}
		// The configured connection of the app owner comes first.
		connections.ReportConnection = owner
		if used := authorization(); len(used) != 1 || !strings.HasPrefix(used[0], "Bearer owner-") {
			t.Fatalf("%v", used)
		}
		// A rejected token is renewed once.
		mock.refuse = []refusal{{code: 401}}
		if used := authorization(); len(used) != 2 || !strings.HasPrefix(used[1], "Bearer owner-") || used[0] == used[1] {
			t.Fatalf("%v", used)
		}
		// A revoked grant falls back to another connection.
		mock.revoked = "owner"
		exec(`DELETE FROM oauth_tokens WHERE connection_id = $1`, owner)
		fresh := connection.New(p, key, client)
		fresh.Atlassian, fresh.ReportConnection = connections.Atlassian, owner
		reporter.API = fresh
		if used := authorization(); len(used) != 1 || !strings.HasPrefix(used[0], "Bearer first-") {
			t.Fatalf("%v", used)
		}
		// Reporting problems say nothing about the connection used.
		if text(`SELECT status FROM connections WHERE id = $1`, first) != "CONNECTED" {
			t.Fatal("status of the reporting connection changed")
		}
	})

	t.Run("job waits for Retry-After", func(t *testing.T) {
		due()
		mock.mu.Lock()
		mock.refuse = []refusal{{code: 429, retryAfter: "3"}}
		mock.mu.Unlock()
		started := time.Now()
		worker, err := queue.New(p, queue.Config{Workers: 1, Workflows: true, Privacy: reporter, RetryPolicy: fastRetry{}})
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer stopWorker(t, worker)
		for deadline := time.Now().Add(40 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			mock.mu.Lock()
			accepted, requests := len(mock.reports), len(mock.tokens)
			mock.mu.Unlock()
			if requests == 1 {
				// Another job must not overtake the waiting one.
				if inserted, err := worker.Insert(ctx, privacy.Args{}, nil); err != nil || !inserted.UniqueSkippedAsDuplicate {
					t.Fatalf("a second job was accepted: %v", err)
				}
			}
			if accepted == 1 {
				if requests != 2 || time.Since(started) < 3*time.Second {
					t.Fatalf("%d requests after %v", requests, time.Since(started))
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the report was not repeated")
			}
		}
	})
}

// failingAPI fails after a number of reports, like a process that stops.
type failingAPI struct {
	privacy.API
	allow int
}

func (f *failingAPI) ReportAccounts(ctx context.Context, accounts []connection.ReportedAccount) (connection.ReportAnswer, error) {
	if f.allow == 0 {
		return connection.ReportAnswer{}, errors.New("interrupted")
	}
	f.allow--
	return f.API.ReportAccounts(ctx, accounts)
}
