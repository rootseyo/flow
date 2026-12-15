package integrations

import (
	"encoding/json"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

// Example execution inputs for the editor's test run (TASKS: test trigger).
// They use the same envelope as real events; identifiers are placeholders.

var sampleTime = time.Date(2026, 1, 15, 9, 0, 0, 0, time.UTC)

const (
	sampleID        = "00000000-0000-4000-8000-000000000001"
	sampleWorkspace = "00000000-0000-4000-8000-000000000002"
)

func sampleEvent(e connector.Event) json.RawMessage {
	e.SchemaVersion = connector.EventSchemaVersion
	e.ID, e.WorkspaceID, e.CorrelationID = sampleID, sampleWorkspace, sampleID
	e.OccurredAt, e.ReceivedAt = sampleTime, sampleTime.Add(30*time.Second)
	if e.Changes == nil {
		e.Changes = []connector.Change{}
	}
	out, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}
	return out
}

func raw(value any) json.RawMessage {
	out, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return out
}

func jiraSample() json.RawMessage {
	status := func(name, category string) map[string]any {
		return map[string]any{"id": "10001", "name": name, "statusCategory": map[string]any{"key": category, "name": name}}
	}
	person := func(id, name string) map[string]any {
		return map[string]any{"accountId": id, "displayName": name}
	}
	issue := map[string]any{
		"id": "10042", "key": "DEV-42", "self": "https://example.atlassian.net/rest/api/3/issue/10042",
		"fields": map[string]any{
			"summary":    "Login fails after password reset",
			"status":     status("In Progress", "indeterminate"),
			"issuetype":  map[string]any{"id": "10002", "name": "Bug"},
			"project":    map[string]any{"id": "10000", "key": "DEV", "name": "Development"},
			"priority":   map[string]any{"id": "2", "name": "High"},
			"assignee":   person("5b10ac8d82e05b22cc7d4ef5", "Kim Minji"),
			"reporter":   person("5b10a2844c20165700ede21g", "Lee Jisoo"),
			"labels":     []string{"customer", "login"},
			"components": []map[string]any{{"id": "10100", "name": "Auth"}},
			"resolution": nil, "duedate": "2026-01-20",
			"created": "2026-01-14T10:12:00.000+0900", "updated": "2026-01-15T18:00:00.000+0900",
		},
	}
	at := sampleTime
	return sampleEvent(connector.Event{
		ConnectionID: "00000000-0000-4000-8000-000000000003", Connector: "jira", Source: "polling",
		Type: jira.EventIssueTransitioned, ResourceID: "10042", ResourceKey: "DEV-42",
		DeduplicationKey: "jira:example:issue:10042:transitioned:1768467600000", Payload: raw(issue),
		Changes: []connector.Change{{
			FieldID: "status", At: &at,
			From: jira.Reduce(raw(status("To Do", "new"))), To: jira.Reduce(raw(status("In Progress", "indeterminate"))),
		}},
	})
}

func scheduleSample() json.RawMessage {
	return sampleEvent(connector.Event{
		Connector: "schedule", Source: "schedule", Type: schedule.EventType, ResourceID: sampleID, ResourceKey: "schedule",
		DeduplicationKey: "schedule:example", Payload: raw(map[string]any{"scheduledAt": sampleTime, "cron": "0 9 * * 1-5", "timeZone": "Asia/Seoul"}),
	})
}

func webhookSample() json.RawMessage {
	return sampleEvent(connector.Event{
		Connector: "webhook", Source: "webhook", Type: webhook.EventType, ResourceID: sampleID, ResourceKey: "webhook",
		DeduplicationKey: "webhook:example", Payload: raw(map[string]any{
			"body":    map[string]any{"event": "build.finished", "status": "failed", "build": map[string]any{"id": 128, "branch": "main"}},
			"headers": map[string]string{"content-type": "application/json", "user-agent": "ci-server/2.4", "x-request-id": "b7c1e2"},
			"query":   map[string]string{"source": "ci"},
		}),
	})
}
