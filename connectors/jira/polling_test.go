package jira

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

func TestNormalizeIgnoresEncodingDifferences(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	current := &connector.Resource{ID: "1", Key: "DEV-1", CreatedAt: start.Add(-time.Hour), UpdatedAt: start.Add(time.Minute),
		Fields: map[string]json.RawMessage{
			"status":      json.RawMessage(`{"self":"x","id":"3","name":"Done","iconUrl":"y"}`),
			"description": json.RawMessage(`{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Hi"}]}]}`),
			"summary":     json.RawMessage(`"Same"`),
		}}
	// As returned by jsonb: other key order and whitespace.
	previous := &connector.Resource{ID: "1", UpdatedAt: start, Fields: map[string]json.RawMessage{
		"status":      json.RawMessage(`{"name": "To Do", "id": "1"}`),
		"description": json.RawMessage(`{"text": "Hi", "sha256": "` + sha("Hi") + `"}`),
		"summary":     json.RawMessage(`"Same"`),
	}}
	events := Normalizer{Tenant: "t"}.Normalize(previous, current, start)
	if len(events) != 2 || events[0].Type != EventIssueUpdated || events[1].Type != EventIssueTransitioned {
		t.Fatalf("unexpected events %+v", events)
	}
	if len(events[0].Changes) != 1 || events[0].Changes[0].FieldID != "status" {
		t.Fatalf("only the status changed: %+v", events[0].Changes)
	}
	if events[0].DeduplicationKey == events[1].DeduplicationKey {
		t.Fatal("event types need distinct keys")
	}
	// The same observation again yields no events.
	if again := (Normalizer{Tenant: "t"}).Normalize(&connector.Resource{ID: "1", UpdatedAt: current.UpdatedAt, Fields: Snapshot(current.Fields)}, current, start); len(again) != 0 {
		t.Fatalf("repeated observation produced %d events", len(again))
	}
}

func TestNormalizeFirstObservation(t *testing.T) {
	start := time.Now()
	fresh := &connector.Resource{ID: "2", CreatedAt: start, UpdatedAt: start}
	old := &connector.Resource{ID: "3", CreatedAt: start.Add(-time.Hour), UpdatedAt: start.Add(time.Second)}
	stale := &connector.Resource{ID: "4", CreatedAt: start.Add(-time.Hour), UpdatedAt: start.Add(-time.Minute)}
	n := Normalizer{Tenant: "t"}
	if e := n.Normalize(nil, fresh, start); len(e) != 1 || e[0].Type != EventIssueCreated || e[0].DeduplicationKey != "jira:t:issue:2:created" {
		t.Fatalf("created: %+v", e)
	}
	if e := n.Normalize(nil, old, start); len(e) != 1 || e[0].Type != EventIssueUpdated || len(e[0].Changes) != 0 {
		t.Fatalf("first update of an older issue: %+v", e)
	}
	if e := n.Normalize(nil, stale, start); len(e) != 0 {
		t.Fatal("changes before the stream start must be ignored")
	}
}

func TestWindowJQL(t *testing.T) {
	zone, _ := time.LoadLocation("Asia/Seoul")
	start := time.Date(2026, 11, 25, 1, 2, 30, 0, time.UTC)
	got := WindowJQL(" project = DEV ", start, start.Add(90*time.Second), zone)
	want := `(project = DEV) AND updated >= "2026/11/25 10:02" AND updated <= "2026/11/25 10:05" ORDER BY updated ASC, key ASC`
	if got != want {
		t.Fatalf("got %s", got)
	}
	for _, bad := range []string{"", "project = DEV ORDER BY key", "a\nb"} {
		if ValidScope(bad) == nil {
			t.Errorf("accepted scope %q", bad)
		}
	}
}

func sha(text string) string {
	var out struct {
		SHA string `json:"sha256"`
	}
	json.Unmarshal(Reduce(json.RawMessage(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"`+text+`"}]}]}`)), &out)
	return out.SHA
}
