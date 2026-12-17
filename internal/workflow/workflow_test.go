package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
)

// runInMemory follows the worker's step semantics without PostgreSQL.
func runInMemory(t *testing.T, document string, input string) ([]string, map[string]string, map[string]string) {
	t.Helper()
	plan, err := compile(json.RawMessage(document))
	if err != nil {
		t.Fatal(err)
	}
	value, err := asCELValue([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	run := checkpoint{plan: plan, input: value.(map[string]any), rawInput: json.RawMessage(input), results: map[string]nodeResult{}}
	order := []string{}
	statuses, outputs := map[string]string{}, map[string]string{}
	for run.next < len(plan) {
		node := plan[run.next]
		status, output, branch, code := skipped, json.RawMessage(nil), "", ""
		if run.shouldRun(node) {
			output, branch, code = run.evaluate(context.Background(), node)
			status = succeeded
			if code != "" {
				status = failed
				entry := dbsql.SaveWorkflowNodeExecutionParams{Status: status, ErrorCode: code, Output: output}
				run.handleFailure(node, &entry)
				branch, output = entry.Branch, entry.Output
			}
		}
		if err := run.addResult(node.id, status, branch, output); err != nil {
			t.Fatal(err)
		}
		order = append(order, node.id)
		statuses[node.id], outputs[node.id] = status+code, string(output)
		run.next++
		if status == failed && !handled(status, branch) {
			break
		}
	}
	return order, statuses, outputs
}

const branching = `{
  "schemaVersion": 1,
  "nodes": [
    {"id": "start", "type": "core.trigger", "config": {}},
    {"id": "urgent", "type": "core.condition", "config": {"expression": "input.priority == 'High'"}},
    {"id": "escalate", "type": "core.transform", "config": {"expression": "{'queue': 'oncall', 'key': input.key}"}},
    {"id": "backlog", "type": "core.transform", "config": {"expression": "{'queue': 'triage', 'key': input.key}"}},
    {"id": "labels", "type": "core.forEach", "config": {"items": "input.labels", "expression": "item + '-' + string(index)", "maxItems": 5}},
    {"id": "summary", "type": "core.transform", "config": {"expression": "{'routed': has(nodes.escalate) ? nodes.escalate.queue : nodes.backlog.queue, 'labels': nodes.labels}"}}
  ],
  "edges": [
    {"from": "start", "to": "urgent"},
    {"from": "urgent", "to": "escalate", "when": "true"},
    {"from": "urgent", "to": "backlog", "when": "false"},
    {"from": "escalate", "to": "labels"},
    {"from": "backlog", "to": "labels"},
    {"from": "labels", "to": "summary"}
  ]
}`

func TestBranchingExecution(t *testing.T) {
	order, statuses, outputs := runInMemory(t, branching, `{"key": "OPS-1", "priority": "High", "labels": ["a", "b"], "count": 9007199254740993}`)
	if got := strings.Join(order, ","); got != "start,urgent,escalate,backlog,labels,summary" {
		t.Fatalf("unexpected order %s", got)
	}
	want := map[string]string{"start": succeeded, "urgent": succeeded, "escalate": succeeded, "backlog": skipped, "labels": succeeded, "summary": succeeded}
	for id, status := range want {
		if statuses[id] != status {
			t.Errorf("%s: got %s want %s", id, statuses[id], status)
		}
	}
	if !strings.Contains(outputs["start"], "9007199254740993") {
		t.Errorf("trigger output lost integer precision: %s", outputs["start"])
	}
	if outputs["urgent"] != "true" || outputs["summary"] != `{"labels":["a-0","b-1"],"routed":"oncall"}` {
		t.Errorf("unexpected outputs %v", outputs)
	}

	_, statuses, outputs = runInMemory(t, branching, `{"key": "OPS-2", "priority": "Low", "labels": []}`)
	if statuses["escalate"] != skipped || statuses["backlog"] != succeeded || outputs["summary"] != `{"labels":[],"routed":"triage"}` {
		t.Fatalf("false branch: %v %v", statuses, outputs)
	}
}

func TestSkippedPropagation(t *testing.T) {
	document := `{"schemaVersion": 1, "nodes": [
	  {"id": "start", "type": "core.trigger", "config": {}},
	  {"id": "gate", "type": "core.condition", "config": {"expression": "false"}},
	  {"id": "a", "type": "core.transform", "config": {"expression": "1"}},
	  {"id": "b", "type": "core.transform", "config": {"expression": "nodes.a + 1"}}
	], "edges": [
	  {"from": "start", "to": "gate"}, {"from": "gate", "to": "a", "when": "true"}, {"from": "a", "to": "b"}
	]}`
	_, statuses, _ := runInMemory(t, document, `{}`)
	if statuses["a"] != skipped || statuses["b"] != skipped {
		t.Fatalf("downstream of an untaken branch must be skipped: %v", statuses)
	}
}

func TestRuntimeFailures(t *testing.T) {
	items := make([]string, 200)
	for i := range items {
		items[i] = fmt.Sprint(i)
	}
	big := `{"items": [` + strings.Join(items, ",") + `]}`
	cases := map[string]struct{ node, input, code string }{
		"loop limit":   {`{"id": "n", "type": "core.forEach", "config": {"items": "input.items", "expression": "item", "maxItems": 3}}`, `{"items": [1, 2, 3, 4]}`, "loop_limit_exceeded"},
		"cost budget":  {`{"id": "n", "type": "core.transform", "config": {"expression": "input.items.map(x, input.items.map(y, x * y))"}}`, big, "expression_budget_exceeded"},
		"missing key":  {`{"id": "n", "type": "core.transform", "config": {"expression": "input.absent"}}`, `{}`, "expression_failed"},
		"dynamic bool": {`{"id": "n", "type": "core.condition", "config": {"expression": "input.flag"}}`, `{"flag": "yes"}`, "expression_failed"},
		"stop node":    {`{"id": "n", "type": "core.fail", "config": {}}`, `{}`, "workflow_stopped"},
		"loop items":   {`{"id": "n", "type": "core.forEach", "config": {"items": "input.items", "expression": "item", "maxItems": 3}}`, `{"items": "abc"}`, "expression_failed"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			document := `{"schemaVersion": 1, "nodes": [{"id": "start", "type": "core.trigger", "config": {}}, ` + tc.node + `], "edges": [{"from": "start", "to": "n"}]}`
			_, statuses, _ := runInMemory(t, document, tc.input)
			if statuses["n"] != failed+tc.code {
				t.Fatalf("got %q want %q", statuses["n"], failed+tc.code)
			}
		})
	}
}

func TestValidation(t *testing.T) {
	trigger := `{"id": "start", "type": "core.trigger", "config": {}}`
	transform := func(id, expression string) string {
		return fmt.Sprintf(`{"id": %q, "type": "core.transform", "config": {"expression": %q}}`, id, expression)
	}
	doc := func(nodes []string, edges string) string {
		return `{"schemaVersion": 1, "nodes": [` + strings.Join(nodes, ",") + `], "edges": [` + edges + `]}`
	}
	cases := map[string]struct{ document, message string }{
		"not json":       {`{`, "invalid workflow JSON"},
		"schema version": {`{"schemaVersion": 2, "nodes": [], "edges": []}`, "schemaVersion"},
		"no trigger":     {doc([]string{transform("a", "1")}, ``), "exactly one trigger"},
		"two triggers":   {doc([]string{trigger, `{"id": "again", "type": "core.trigger", "config": {}}`}, `{"from": "start", "to": "again"}`), "exactly one trigger"},
		"duplicate id":   {doc([]string{trigger, transform("start", "1")}, ``), "duplicate node ID"},
		"unknown type":   {doc([]string{trigger, `{"id": "x", "type": "jira.delete", "config": {}}`}, `{"from": "start", "to": "x"}`), "unknown node type"},
		"extra config":   {doc([]string{trigger, `{"id": "x", "type": "core.transform", "config": {"expression": "1", "other": 1}}`}, `{"from": "start", "to": "x"}`), "node \"x\""},
		"cel syntax":     {doc([]string{trigger, transform("x", "1 +")}, `{"from": "start", "to": "x"}`), "node \"x\""},
		"cel variable":   {doc([]string{trigger, transform("x", "secrets.token")}, `{"from": "start", "to": "x"}`), "undeclared reference"},
		"condition type": {doc([]string{trigger, `{"id": "x", "type": "core.condition", "config": {"expression": "'yes'"}}`}, `{"from": "start", "to": "x"}`), "must return bool"},
		"disconnected":   {doc([]string{trigger, transform("x", "1")}, ``), "disconnected"},
		"unknown edge":   {doc([]string{trigger}, `{"from": "start", "to": "ghost"}`), "unknown node"},
		"into trigger":   {doc([]string{trigger, transform("x", "1")}, `{"from": "start", "to": "x"}, {"from": "x", "to": "start"}`), "invalid edge"},
		"bad branch":     {doc([]string{trigger, transform("x", "1"), transform("y", "2")}, `{"from": "start", "to": "x"}, {"from": "x", "to": "y", "when": "true"}`), "cannot emit branch"},
		"duplicate edge": {doc([]string{trigger, transform("x", "1")}, `{"from": "start", "to": "x"}, {"from": "start", "to": "x"}`), "duplicate edge"},
		"cycle": {doc([]string{trigger, transform("x", "1"), transform("y", "2")},
			`{"from": "start", "to": "x"}, {"from": "x", "to": "y"}, {"from": "y", "to": "x"}`), "cycle"},
		"loop maximum": {doc([]string{trigger, `{"id": "x", "type": "core.forEach", "config": {"items": "[]", "expression": "item", "maxItems": 51}}`}, `{"from": "start", "to": "x"}`), "node \"x\""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := Validate(json.RawMessage(tc.document))
			if _, ok := err.(ValidationError); !ok || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("got %v, want ValidationError containing %q", err, tc.message)
			}
		})
	}
	if err := Validate(json.RawMessage(branching)); err != nil {
		t.Fatal(err)
	}
}

func TestOutputLimits(t *testing.T) {
	document := `{"schemaVersion": 1, "nodes": [{"id": "start", "type": "core.trigger", "config": {}},
	  {"id": "n", "type": "core.transform", "config": {"expression": "input.s + input.s"}}], "edges": [{"from": "start", "to": "n"}]}`
	input := `{"s": "` + strings.Repeat("x", 40<<10) + `"}`
	_, statuses, _ := runInMemory(t, document, input)
	if statuses["n"] != failed+errOutput.Error() {
		t.Fatalf("got %q", statuses["n"])
	}
}

type noAction struct{}

func (noAction) Perform(context.Context, ActionCall) (any, error) { return nil, nil }
func (noAction) Reconcile(context.Context, ActionCall) (any, bool, error) {
	return nil, false, nil
}

func TestAdministratorOnlySteps(t *testing.T) {
	r := newRegistry([]Extension{{
		Type:   "test.run",
		Schema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"task":{"type":"string"}}}`),
		Action: noAction{},
		AdministratorOnly: func(config map[string]any) bool {
			_, command := config["command"]
			return command
		},
	}})
	document := func(config string) json.RawMessage {
		return json.RawMessage(`{"schemaVersion":1,"nodes":[{"id":"start","type":"core.trigger","config":{}},` +
			`{"id":"run","type":"test.run","config":` + config + `}],"edges":[{"from":"start","to":"run"}]}`)
	}
	if r.requiresAdministrator(document(`{"task":"build"}`)) {
		t.Fatal("a named task should not require an administrator")
	}
	if !r.requiresAdministrator(document(`{"command":"make"}`)) {
		t.Fatal("a shell command should require an administrator")
	}
}

func TestPermanentFailureKeepsItsDetail(t *testing.T) {
	detail := map[string]any{"exitCode": 2, "output": "missing file\n"}
	outcome := classify(&ActionError{Code: "agent_task_failed", Permanent: true, Detail: detail}, 1)
	if outcome.state != failed || outcome.errorCode != "agent_task_failed" || outcome.output == nil || outcome.retry != nil {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	// Retried failures carry no output.
	if outcome := classify(&ActionError{Code: "busy", Detail: detail}, 1); outcome.output != nil {
		t.Fatalf("retryable failure kept output: %+v", outcome)
	}
}

const continueOnError = `{
  "schemaVersion": 1,
  "nodes": [
    {"id": "start", "type": "core.trigger", "config": {}},
    {"id": "read", "type": "core.transform", "config": {"expression": "input.missing.value"}, "onError": "continue"},
    {"id": "use", "type": "core.transform", "config": {"expression": "nodes.read"}},
    {"id": "recover", "type": "core.transform", "config": {"expression": "{'failed': nodes.read.error}"}},
    {"id": "after", "type": "core.transform", "config": {"expression": "'done'"}}
  ],
  "edges": [
    {"from": "start", "to": "read"},
    {"from": "read", "to": "use"},
    {"from": "read", "to": "recover", "when": "error"},
    {"from": "use", "to": "after"},
    {"from": "recover", "to": "after"}
  ]
}`

func TestContinueOnError(t *testing.T) {
	order, statuses, outputs := runInMemory(t, continueOnError, `{}`)
	if got := strings.Join(order, ","); got != "start,read,use,recover,after" {
		t.Fatalf("unexpected order %s", got)
	}
	if !strings.HasPrefix(statuses["read"], failed) || statuses["use"] != skipped || statuses["recover"] != succeeded || statuses["after"] != succeeded {
		t.Fatalf("statuses %v", statuses)
	}
	if !strings.Contains(outputs["read"], `"error"`) || !strings.Contains(outputs["recover"], `"failed"`) {
		t.Fatalf("outputs %v", outputs)
	}
	// Without a failure the error branch is skipped and the normal path runs.
	_, statuses, _ = runInMemory(t, continueOnError, `{"missing": {"value": 1}}`)
	if statuses["read"] != succeeded || statuses["use"] != succeeded || statuses["recover"] != skipped || statuses["after"] != succeeded {
		t.Fatalf("statuses without failure %v", statuses)
	}
	// The default still stops the execution at the failure.
	stop := strings.Replace(strings.Replace(continueOnError, `, "onError": "continue"`, "", 1), `,
    {"from": "read", "to": "recover", "when": "error"}`, "", 1)
	stop = strings.Replace(stop, `{"from": "recover", "to": "after"}`, `{"from": "start", "to": "recover"}`, 1)
	order, _, _ = runInMemory(t, stop, `{}`)
	if got := strings.Join(order, ","); got != "start,read" {
		t.Fatalf("stop: unexpected order %s", got)
	}
}

func TestErrorBranchValidation(t *testing.T) {
	for name, document := range map[string]string{
		"error edge without continue": `{"schemaVersion": 1, "nodes": [
		  {"id": "start", "type": "core.trigger", "config": {}},
		  {"id": "a", "type": "core.transform", "config": {"expression": "1"}},
		  {"id": "b", "type": "core.transform", "config": {"expression": "2"}}],
		  "edges": [{"from": "start", "to": "a"}, {"from": "a", "to": "b", "when": "error"}]}`,
		"trigger continues": `{"schemaVersion": 1, "nodes": [
		  {"id": "start", "type": "core.trigger", "config": {}, "onError": "continue"}], "edges": []}`,
		"unknown policy": `{"schemaVersion": 1, "nodes": [
		  {"id": "start", "type": "core.trigger", "config": {}},
		  {"id": "a", "type": "core.transform", "config": {"expression": "1"}, "onError": "retry"}],
		  "edges": [{"from": "start", "to": "a"}]}`,
	} {
		if err := Validate(json.RawMessage(document)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := Validate(json.RawMessage(continueOnError)); err != nil {
		t.Fatal(err)
	}
}

func TestTemplateFields(t *testing.T) {
	r := newRegistry([]Extension{{
		Type:      "test.prompt",
		Schema:    json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"},"limit":{"type":"integer"}}}`),
		Action:    noAction{},
		Templates: []string{"prompt"},
	}})
	_, evaluate, err := r.build(Node{ID: "p", Type: "test.prompt", Config: map[string]any{
		"prompt": "Summarize {{ input.key }}: {{input.fields}} {{ input.missing_ok ? 'x' : '' }}done", "limit": json.Number("3"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	value, _, err := evaluate(context.Background(), map[string]any{
		"input": map[string]any{"key": "BF-1", "fields": map[string]any{"a": 1}, "missing_ok": false}, "nodes": map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	params := value.(map[string]any)
	if params["prompt"] != `Summarize BF-1: {"a":1} done` || params["limit"] != int64(3) {
		t.Fatalf("unexpected params %v", params)
	}
	for _, bad := range []string{"open {{ input.key", "empty {{ }}", "{{ input. }}"} {
		if _, _, err := r.build(Node{ID: "p", Type: "test.prompt", Config: map[string]any{"prompt": bad}}); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
