package tests

import (
	"context"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
)

// TestIntegrationMigrationPreservesData upgrades a database that holds Phase 4
// data to the integration platform schema, rolls the upgrade back and applies
// it again. Existing workflows, executions and connections must survive.
func TestIntegrationMigrationPreservesData(t *testing.T) {
	p, _ := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := database.MigrateTo(ctx, p, 4); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO users (id, email, password_hash) VALUES ('11111111-1111-1111-1111-111111111111', 'a@example.test', 'x')`,
		`INSERT INTO workspaces (id, name, timezone) VALUES ('22222222-2222-2222-2222-222222222222', 'Ops', 'UTC')`,
		`INSERT INTO connections (id, workspace_id, name, auth_type, site, email)
		 VALUES ('33333333-3333-3333-3333-333333333333', '22222222-2222-2222-2222-222222222222', 'Legacy', 'api_token', 'https://demo.atlassian.net', 'j@example.test')`,
		`INSERT INTO credentials (connection_id, key_version, ciphertext) VALUES ('33333333-3333-3333-3333-333333333333', 1, '\x00')`,
		`INSERT INTO workflows (id, workspace_id, name) VALUES ('44444444-4444-4444-4444-444444444444', '22222222-2222-2222-2222-222222222222', 'Existing')`,
		`INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, published_by)
		 VALUES ('22222222-2222-2222-2222-222222222222', '44444444-4444-4444-4444-444444444444', 1, '{"schemaVersion":1}', '11111111-1111-1111-1111-111111111111')`,
		`INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, status)
		 VALUES ('55555555-5555-5555-5555-555555555555', '22222222-2222-2222-2222-222222222222', '44444444-4444-4444-4444-444444444444', 1,
		         '11111111-1111-1111-1111-111111111111', 1, '{"a": 1}', 'succeeded')`,
	} {
		if _, err := p.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	check := func(stage string) {
		t.Helper()
		var name, auth, input, status string
		if err := p.QueryRow(ctx, `SELECT c.name, c.auth_type, x.input::text, x.status FROM connections c, workflow_executions x
			WHERE c.id = '33333333-3333-3333-3333-333333333333' AND x.id = '55555555-5555-5555-5555-555555555555'`).Scan(&name, &auth, &input, &status); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		if name != "Legacy" || auth != "api_token" || input != `{"a": 1}` || status != "succeeded" {
			t.Fatalf("%s: data changed: %s %s %s %s", stage, name, auth, input, status)
		}
	}
	if err := database.MigrateTo(ctx, p, 5); err != nil {
		t.Fatal(err)
	}
	check("upgrade")
	var connector, mode, status string
	if err := p.QueryRow(ctx, `SELECT connector, event_mode, status FROM connections`).Scan(&connector, &mode, &status); err != nil {
		t.Fatal(err)
	}
	if connector != "jira" || mode != "polling" || status != "CONFIGURATION_REQUIRED" {
		t.Fatalf("unexpected defaults %s %s %s", connector, mode, status)
	}
	if err := database.MigrateTo(ctx, p, 4); err != nil {
		t.Fatal(err)
	}
	check("rollback")
	if err := database.Migrate(ctx, p); err != nil {
		t.Fatal(err)
	}
	check("reapply")
	var trigger string
	if err := p.QueryRow(ctx, `SELECT trigger_kind FROM workflow_executions WHERE id = '55555555-5555-5555-5555-555555555555'`).Scan(&trigger); err != nil || trigger != "manual" {
		t.Fatalf("existing execution trigger kind %q: %v", trigger, err)
	}
}
