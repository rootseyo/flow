package integrations

import (
	"testing"

	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
)

func TestJiraCreateIssueFieldsAndRegistration(t *testing.T) {
	Register()
	found := false
	for _, nt := range workflow.NodeTypes() {
		if nt.Type == JiraCreateIssue {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("%s is not registered", JiraCreateIssue)
	}

	_, fields, err := createIssueFields(workflow.ActionCall{Params: map[string]any{
		"project":   "DEV",
		"summary":   "Server disk full",
		"issueType": "Bug",
		"fields":    map[string]any{"labels": []string{"ops"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if string(fields["project"]) != `{"key":"DEV"}` {
		t.Fatalf("unexpected project: %s", fields["project"])
	}
	if string(fields["summary"]) != `"Server disk full"` {
		t.Fatalf("unexpected summary: %s", fields["summary"])
	}
	if string(fields["issuetype"]) != `{"name":"Bug"}` {
		t.Fatalf("unexpected issuetype: %s", fields["issuetype"])
	}
	if string(fields["labels"]) != `["ops"]` {
		t.Fatalf("unexpected labels: %s", fields["labels"])
	}

	// Numeric project and issueType IDs map to id objects.
	_, fields, err = createIssueFields(workflow.ActionCall{Params: map[string]any{
		"project":   "10001",
		"summary":   "ID based",
		"issueType": "10002",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if string(fields["project"]) != `{"id":"10001"}` || string(fields["issuetype"]) != `{"id":"10002"}` {
		t.Fatalf("unexpected id mapping: project=%s issuetype=%s", fields["project"], fields["issuetype"])
	}

	if _, _, err := createIssueFields(workflow.ActionCall{Params: map[string]any{"summary": "x", "issueType": "Task"}}); err == nil {
		t.Fatal("expected error for missing project")
	}
	if _, _, err := createIssueFields(workflow.ActionCall{Params: map[string]any{"project": "DEV", "issueType": "Task"}}); err == nil {
		t.Fatal("expected error for missing summary")
	}
}
