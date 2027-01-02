package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/usage"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	JiraCreateIssue     = "jira.createIssue"
	JiraUpdateIssue     = "jira.updateIssue"
	JiraTransitionIssue = "jira.transitionIssue"
	JiraAddComment      = "jira.addComment"
)

type runtime struct {
	connections *connection.Service
	pool        *pgxpool.Pool
}

var deps atomic.Pointer[runtime]

// Configure supplies the services action nodes need at run time. Without it
// (no credential key), actions fail with connections_disabled.
func Configure(pool *pgxpool.Pool, connections *connection.Service) {
	if connections == nil {
		deps.Store(nil)
		return
	}
	deps.Store(&runtime{connections: connections, pool: pool})
}

func expression(defaultValue string) map[string]any {
	property := map[string]any{"type": "string", "minLength": 1, "maxLength": 2048}
	if defaultValue != "" {
		property["default"] = defaultValue
	}
	return property
}

var actionProperties = map[string]any{
	"project":      expression(""),
	"summary":      expression(""),
	"issueType":    expression("'Task'"),
	"issue":        expression("input.resourceKey"),
	"fields":       expression(""),
	"targetStatus": expression(""),
	"text":         expression(""),
	"query":        expression("'assignee is EMPTY AND statusCategory != Done ORDER BY created DESC'"),
	"maxResults":   map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 20},
	"space":        expression(""),
	"title":        expression(""),
	"body":         expression(""),
	"parentId":     expression(""),
	"page":         expression(""),
	"to":           expression(""),
	"subject":      expression(""),
}

// ConnectionProperty is the connectionId field of a node. x-connector limits
// the editor's choices to connections of that connector.
func ConnectionProperty(connectorType string) map[string]any {
	return map[string]any{"type": "string", "pattern": "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", "x-options": "connections", "x-connector": connectorType}
}

// actionSchema builds a configuration schema. Every field except connectionId
// and maxResults is a CEL expression.
func actionSchema(connectorType string, required []string, optional ...string) json.RawMessage {
	properties := map[string]any{"connectionId": ConnectionProperty(connectorType)}
	for _, name := range append(append([]string{}, required...), optional...) {
		properties[name] = actionProperties[name]
	}
	doc, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false,
		"required": append([]string{"connectionId"}, required...), "properties": properties,
	})
	return doc
}

func registerActions() {
	workflow.Register(workflow.Extension{
		Type: JiraCreateIssue, Schema: actionSchema("jira", []string{"project", "summary", "issueType"}, "fields"),
		Action: createIssue{}, Expressions: []string{"project", "summary", "issueType", "fields"},
	})
	workflow.Register(workflow.Extension{
		Type: JiraUpdateIssue, Schema: actionSchema("jira", []string{"issue", "fields"}),
		Action: updateIssue{}, Expressions: []string{"issue", "fields"},
	})
	workflow.Register(workflow.Extension{
		Type: JiraTransitionIssue, Schema: actionSchema("jira", []string{"issue", "targetStatus"}, "fields"),
		Action: transitionIssue{}, Expressions: []string{"issue", "targetStatus", "fields"},
	})
	workflow.Register(workflow.Extension{
		Type: JiraAddComment, Schema: actionSchema("jira", []string{"issue", "text"}),
		Action: addComment{}, Expressions: []string{"issue", "text"},
	})
	registerMoreActions()
	registerHTTPAction()
	registerAIAction()
	registerApproval()
}

type target struct {
	rt    connection.Runtime
	issue string
	deps  *runtime
}

// resolve checks the connection belongs to the execution's workspace, is of
// the expected connector and is not paused by a rate limit.
func resolveConnection(ctx context.Context, call workflow.ActionCall, connectorType string) (target, error) {
	d := deps.Load()
	if d == nil {
		return target{}, &workflow.ActionError{Code: "connections_disabled", Permanent: true}
	}
	id, _ := call.Params["connectionId"].(string)
	rt, err := d.connections.Resolve(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && rt.Workspace != call.Workspace) {
		return target{}, &workflow.ActionError{Code: "connection_not_found", Permanent: true}
	}
	if err != nil {
		return target{}, err
	}
	if rt.Connector != connectorType {
		return target{}, &workflow.ActionError{Code: "wrong_connection_type", Permanent: true}
	}
	if wait := time.Until(rt.RateLimitedUntil); wait > 0 {
		return target{}, &workflow.ActionError{Code: connectorType + "_rate_limited", RetryAfter: wait}
	}
	return target{rt: rt, deps: d}, nil
}

// resolve is resolveConnection for Jira issue actions.
func resolve(ctx context.Context, call workflow.ActionCall) (target, error) {
	t, err := resolveConnection(ctx, call, "jira")
	if err != nil {
		return t, err
	}
	if t.issue, _ = call.Params["issue"].(string); t.issue == "" {
		return target{}, &workflow.ActionError{Code: "invalid_issue", Permanent: true}
	}
	return t, nil
}

// observe records usage and health and converts connector errors to action errors.
func (t target) observe(ctx context.Context, started time.Time, err error) error {
	t.deps.connections.Observe(ctx, t.rt.ID, usage.Action, started, err)
	if err == nil {
		return nil
	}
	var input jira.ErrInput
	if errors.As(err, &input) {
		return &workflow.ActionError{Code: string(input), Permanent: true}
	}
	var upstream *jira.UpstreamError
	if !errors.As(err, &upstream) {
		return classify("jira", err)
	}
	switch {
	case upstream.Uncertain:
		return &workflow.ActionError{Code: "jira_write_uncertain", Uncertain: true}
	case upstream.Status == 429:
		wait := upstream.RetryAfter()
		if wait <= 0 {
			wait = 30 * time.Second
		}
		return &workflow.ActionError{Code: "jira_rate_limited", RetryAfter: wait}
	case upstream.Class() == connector.ErrAuthentication || upstream.Status == 403:
		return &workflow.ActionError{Code: "jira_access_denied", Permanent: true}
	case upstream.Status == 404:
		return &workflow.ActionError{Code: "jira_resource_not_found", Permanent: true}
	case upstream.Status >= 400 && upstream.Status < 500:
		return &workflow.ActionError{Code: "jira_request_rejected", Permanent: true}
	default:
		// A read failed or nothing was sent: safe to try again.
		return &workflow.ActionError{Code: "jira_unavailable"}
	}
}

// remember reads the issue version after a write so that the change can be recognised when polled back.
func (t target) remember(ctx context.Context, call workflow.ActionCall) (jira.IssueVersion, error) {
	started := time.Now()
	version, err := t.deps.connections.Jira().Version(ctx, t.rt.Config, t.rt.Auth, t.issue)
	if err := t.observe(ctx, started, err); err != nil {
		return version, err
	}
	err = dbsql.New(t.deps.pool).RecordConnectorWrite(ctx, dbsql.RecordConnectorWriteParams{
		ConnectionID: t.rt.ID, ResourceID: version.ID, ResourceUpdatedAt: pgTime(version.Updated), ExecutionID: call.ExecutionID,
	})
	return version, err
}

func output(action string, version jira.IssueVersion, reconciled bool, extra map[string]any) map[string]any {
	out := map[string]any{"action": action, "issue": version.Key, "issueId": version.ID, "status": version.Status.Name, "reconciled": reconciled}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func fields(call workflow.ActionCall) (map[string]json.RawMessage, error) {
	raw, ok := call.Params["fields"]
	if !ok || raw == nil {
		return nil, nil
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, &workflow.ActionError{Code: "fields_must_be_a_map", Permanent: true}
	}
	result := make(map[string]json.RawMessage, len(object))
	for key, value := range object {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		result[key] = data
	}
	return result, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func createIssueFields(call workflow.ActionCall) (string, map[string]json.RawMessage, error) {
	project, _ := call.Params["project"].(string)
	summary, _ := call.Params["summary"].(string)
	issueType, _ := call.Params["issueType"].(string)
	if project == "" {
		return "", nil, &workflow.ActionError{Code: "invalid_project_id", Permanent: true}
	}
	if summary == "" {
		return "", nil, &workflow.ActionError{Code: "missing_fields", Permanent: true}
	}
	if issueType == "" {
		return "", nil, &workflow.ActionError{Code: "missing_fields", Permanent: true}
	}
	values, err := fields(call)
	if err != nil {
		return "", nil, err
	}
	if values == nil {
		values = make(map[string]json.RawMessage, 3)
	}
	if isDigits(project) {
		values["project"], _ = json.Marshal(map[string]string{"id": project})
	} else {
		values["project"], _ = json.Marshal(map[string]string{"key": project})
	}
	values["summary"], _ = json.Marshal(summary)
	if isDigits(issueType) {
		values["issuetype"], _ = json.Marshal(map[string]string{"id": issueType})
	} else {
		values["issuetype"], _ = json.Marshal(map[string]string{"name": issueType})
	}
	return project, values, nil
}

// createIssue is not idempotent; the issue carries the key in an entity
// property and reconciliation searches recent issues in the project for it.
type createIssue struct{}

func (createIssue) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	t, err := resolveConnection(ctx, call, "jira")
	if err != nil {
		return nil, err
	}
	_, values, err := createIssueFields(call)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	created, err := t.deps.connections.Jira().CreateIssueOnce(ctx, t.rt.Config, t.rt.Auth, values, call.IdempotencyKey)
	if err := t.observe(ctx, started, err); err != nil {
		return nil, err
	}
	t.issue = created.ID
	version, err := t.remember(ctx, call)
	return output("create", version, false, map[string]any{"issue": created.Key, "issueId": created.ID}), err
}

func (createIssue) Reconcile(ctx context.Context, call workflow.ActionCall) (any, bool, error) {
	t, err := resolveConnection(ctx, call, "jira")
	if err != nil {
		return nil, false, err
	}
	project, _ := call.Params["project"].(string)
	started := time.Now()
	created, found, err := t.deps.connections.Jira().FindCreatedIssue(ctx, t.rt.Config, t.rt.Auth, project, call.IdempotencyKey)
	if err := t.observe(ctx, started, err); err != nil || !found {
		return nil, false, err
	}
	t.issue = created.ID
	version, err := t.remember(ctx, call)
	return output("create", version, true, map[string]any{"issue": created.Key, "issueId": created.ID}), true, err
}

// updateIssue sets field values. Setting values is idempotent, so a retry repeats the same request.
type updateIssue struct{}

func (updateIssue) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	t, err := resolve(ctx, call)
	if err != nil {
		return nil, err
	}
	values, err := fields(call)
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, &workflow.ActionError{Code: "missing_fields", Permanent: true}
	}
	started := time.Now()
	_, err = t.deps.connections.Jira().Execute(ctx, t.rt.Config, t.rt.Auth, jira.Operation{Action: "update", Issue: t.issue, Fields: values})
	if err := t.observe(ctx, started, err); err != nil {
		return nil, err
	}
	version, err := t.remember(ctx, call)
	return output("update", version, false, map[string]any{"fields": keys(values)}), err
}

func (updateIssue) Reconcile(context.Context, workflow.ActionCall) (any, bool, error) {
	return nil, false, nil
}

// transitionIssue moves an issue to a status; it is applied when the issue already has that status.
type transitionIssue struct{}

func (transitionIssue) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	t, err := resolve(ctx, call)
	if err != nil {
		return nil, err
	}
	status, _ := call.Params["targetStatus"].(string)
	values, err := fields(call)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	_, err = t.deps.connections.Jira().Execute(ctx, t.rt.Config, t.rt.Auth, jira.Operation{Action: "transition", Issue: t.issue, TargetStatus: status, Fields: values})
	if err := t.observe(ctx, started, err); err != nil {
		return nil, err
	}
	version, err := t.remember(ctx, call)
	return output("transition", version, false, nil), err
}

func (transitionIssue) Reconcile(ctx context.Context, call workflow.ActionCall) (any, bool, error) {
	t, err := resolve(ctx, call)
	if err != nil {
		return nil, false, err
	}
	status, _ := call.Params["targetStatus"].(string)
	started := time.Now()
	version, err := t.deps.connections.Jira().Version(ctx, t.rt.Config, t.rt.Auth, t.issue)
	if err := t.observe(ctx, started, err); err != nil {
		return nil, false, err
	}
	if !version.AtStatus(status) {
		return nil, false, nil
	}
	version, err = t.remember(ctx, call)
	return output("transition", version, true, nil), true, err
}

// addComment is not idempotent; the comment carries the key and reconciliation looks for it.
type addComment struct{}

func (addComment) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	t, err := resolve(ctx, call)
	if err != nil {
		return nil, err
	}
	text, _ := call.Params["text"].(string)
	started := time.Now()
	id, err := t.deps.connections.Jira().CommentOnce(ctx, t.rt.Config, t.rt.Auth, t.issue, text, call.IdempotencyKey)
	if err := t.observe(ctx, started, err); err != nil {
		return nil, err
	}
	version, err := t.remember(ctx, call)
	return output("comment", version, false, map[string]any{"commentId": id}), err
}

func (addComment) Reconcile(ctx context.Context, call workflow.ActionCall) (any, bool, error) {
	t, err := resolve(ctx, call)
	if err != nil {
		return nil, false, err
	}
	started := time.Now()
	id, found, err := t.deps.connections.Jira().FindComment(ctx, t.rt.Config, t.rt.Auth, t.issue, call.IdempotencyKey)
	if err := t.observe(ctx, started, err); err != nil || !found {
		return nil, false, err
	}
	version, err := t.remember(ctx, call)
	return output("comment", version, true, map[string]any{"commentId": id}), true, err
}

func keys(values map[string]json.RawMessage) []string {
	out := make([]string, 0, len(values))
	for k := range values {
		out = append(out, k)
	}
	return out
}
