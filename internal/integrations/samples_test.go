package integrations

import (
	"encoding/json"
	"testing"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

func TestTriggerSamples(t *testing.T) {
	Register()
	for typ, want := range map[string]string{
		JiraTrigger:          jira.EventIssueTransitioned,
		schedule.TriggerType: schedule.EventType,
		webhook.TriggerType:  webhook.EventType,
	} {
		sample, ok := workflow.SampleInput(typ)
		if !ok {
			t.Fatalf("%s has no sample", typ)
		}
		if err := workflow.ValidateInput(sample); err != nil {
			t.Fatalf("%s sample is not a valid input: %v", typ, err)
		}
		var event connector.Event
		if err := json.Unmarshal(sample, &event); err != nil || event.Type != want || event.SchemaVersion != connector.EventSchemaVersion || len(event.Payload) == 0 {
			t.Fatalf("%s sample: %+v %v", typ, event, err)
		}
	}
	for _, typ := range []string{"core.trigger", "core.transform", "jira.transitionIssue", "unknown"} {
		if _, ok := workflow.SampleInput(typ); ok {
			t.Fatalf("%s must have no sample", typ)
		}
	}
	// The Jira sample matches what the normalizer emits for a status change.
	sample, _ := workflow.SampleInput(JiraTrigger)
	var event struct {
		Payload struct {
			Key    string `json:"key"`
			Fields struct {
				Status struct {
					Name string `json:"name"`
				} `json:"status"`
			} `json:"fields"`
		} `json:"payload"`
		Changes []struct {
			FieldID string          `json:"fieldId"`
			To      json.RawMessage `json:"to"`
		} `json:"changes"`
	}
	json.Unmarshal(sample, &event)
	if event.Payload.Key != "DEV-42" || event.Payload.Fields.Status.Name != "In Progress" || len(event.Changes) != 1 ||
		event.Changes[0].FieldID != "status" || string(event.Changes[0].To) != `{"id":"10001","name":"In Progress"}` {
		t.Fatalf("jira sample %+v", event)
	}
}
