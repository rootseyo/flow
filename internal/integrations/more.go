package integrations

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/confluence"
	"github.com/BrightNetworks-kr/B-Flow/connectors/gmail"
	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/oauth"
	"github.com/BrightNetworks-kr/B-Flow/internal/usage"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

const (
	JiraSearchIssues   = "jira.searchIssues"
	ConfluenceCreate   = "confluence.createPage"
	ConfluenceComment  = "confluence.addComment"
	GmailSendEmail     = "gmail.sendEmail"
	maxSearchResults   = 50
	defaultSearchLimit = 20
)

func registerMoreActions() {
	workflow.Register(workflow.Extension{
		Type: JiraSearchIssues, Schema: actionSchema("jira", []string{"query"}, "maxResults"),
		Action: searchIssues{}, Expressions: []string{"query"},
	})
	workflow.Register(workflow.Extension{
		Type: ConfluenceCreate, Schema: actionSchema(confluence.Type, []string{"space", "title", "body"}, "parentId"),
		Action: createPage{}, Expressions: []string{"space", "title", "body", "parentId"},
	})
	workflow.Register(workflow.Extension{
		Type: ConfluenceComment, Schema: actionSchema(confluence.Type, []string{"page", "text"}),
		Action: pageComment{}, Expressions: []string{"page", "text"},
	})
	workflow.Register(workflow.Extension{
		Type: GmailSendEmail, Schema: actionSchema(gmail.Type, []string{"to", "subject", "body"}),
		Action: sendEmail{}, Expressions: []string{"to", "subject", "body"},
	})
}

// classify converts a connector error into an action error. Codes are prefixed with the connector type.
func classify(prefix string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, oauth.ErrNotAuthorized) {
		return &workflow.ActionError{Code: "connection_not_authorized", Permanent: true}
	}
	var input interface{ InputCode() string }
	if errors.As(err, &input) {
		return &workflow.ActionError{Code: input.InputCode(), Permanent: true}
	}
	var jiraInput jira.ErrInput
	if errors.As(err, &jiraInput) {
		return &workflow.ActionError{Code: string(jiraInput), Permanent: true}
	}
	var detail interface {
		HTTPStatus() int
		IsUncertain() bool
	}
	status := 0
	if errors.As(err, &detail) {
		if detail.IsUncertain() {
			return &workflow.ActionError{Code: prefix + "_write_uncertain", Uncertain: true}
		}
		status = detail.HTTPStatus()
	}
	var classified connector.ClassifiedError
	if !errors.As(err, &classified) {
		return err
	}
	switch classified.Class() {
	case connector.ErrRateLimited:
		wait := classified.RetryAfter()
		if wait <= 0 {
			wait = 30 * time.Second
		}
		return &workflow.ActionError{Code: prefix + "_rate_limited", RetryAfter: wait}
	case connector.ErrAuthentication, connector.ErrPermission:
		return &workflow.ActionError{Code: prefix + "_access_denied", Permanent: true}
	case connector.ErrInvalidRequest:
		if status == 404 {
			return &workflow.ActionError{Code: prefix + "_resource_not_found", Permanent: true}
		}
		return &workflow.ActionError{Code: prefix + "_request_rejected", Permanent: true}
	default:
		return &workflow.ActionError{Code: prefix + "_unavailable"}
	}
}

// finish records the request and classifies its error.
func (t target) finish(ctx context.Context, started time.Time, err error) error {
	t.deps.connections.Observe(ctx, t.rt.ID, usage.Action, started, err)
	return classify(t.rt.Connector, err)
}

func text(call workflow.ActionCall, key string) string {
	value, _ := call.Params[key].(string)
	return value
}

// searchIssues is a read; a retry simply searches again.
type searchIssues struct{}

func (searchIssues) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	t, err := resolveConnection(ctx, call, "jira")
	if err != nil {
		return nil, err
	}
	limit := defaultSearchLimit
	switch v := call.Params["maxResults"].(type) {
	case float64:
		limit = int(v)
	case int64:
		limit = int(v)
	case int:
		limit = v
	}
	limit = min(max(limit, 1), maxSearchResults)
	started := time.Now()
	issues, more, err := t.deps.connections.Jira().SearchIssues(ctx, t.rt.Config, t.rt.Auth, text(call, "query"), limit)
	if err := t.observe(ctx, started, err); err != nil {
		return nil, err
	}
	keys := make([]string, len(issues))
	lines := make([]string, len(issues))
	for i, issue := range issues {
		keys[i] = issue.Key
		lines[i] = issue.Key + " [" + issue.Status + "] " + issue.Summary
	}
	// text is a ready-made list for mail and page bodies (CEL has no string join).
	return map[string]any{"issues": issues, "keys": keys, "count": len(issues), "more": more, "text": strings.Join(lines, "\n")}, nil
}

func (searchIssues) Reconcile(context.Context, workflow.ActionCall) (any, bool, error) {
	return nil, false, nil
}

func newPage(call workflow.ActionCall) confluence.NewPage {
	return confluence.NewPage{Space: strings.TrimSpace(text(call, "space")), Title: strings.TrimSpace(text(call, "title")),
		Body: text(call, "body"), ParentID: strings.TrimSpace(text(call, "parentId"))}
}

func pageOutput(page confluence.Page, space string, reconciled bool) map[string]any {
	return map[string]any{"pageId": page.ID, "title": page.Title, "url": page.URL, "space": space, "reconciled": reconciled}
}

// createPage creates a Confluence page. Titles are unique within a space, so
// reconciliation looks the title up.
type createPage struct{}

func (createPage) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	page := newPage(call)
	if err := page.Validate(); err != nil {
		return nil, classify(confluence.Type, err)
	}
	t, err := resolveConnection(ctx, call, confluence.Type)
	if err != nil {
		return nil, err
	}
	client := t.deps.connections.Confluence()
	started := time.Now()
	spaceID, err := client.SpaceID(ctx, t.rt.Config.CloudID, t.rt.Auth, page.Space)
	if err := t.finish(ctx, started, err); err != nil {
		return nil, err
	}
	started = time.Now()
	created, err := client.CreatePage(ctx, t.rt.Config.CloudID, t.rt.Auth, spaceID, page)
	if err := t.finish(ctx, started, err); err != nil {
		return nil, err
	}
	return pageOutput(created, page.Space, false), nil
}

func (createPage) Reconcile(ctx context.Context, call workflow.ActionCall) (any, bool, error) {
	page := newPage(call)
	t, err := resolveConnection(ctx, call, confluence.Type)
	if err != nil {
		return nil, false, err
	}
	client := t.deps.connections.Confluence()
	started := time.Now()
	spaceID, err := client.SpaceID(ctx, t.rt.Config.CloudID, t.rt.Auth, page.Space)
	if err := t.finish(ctx, started, err); err != nil {
		return nil, false, err
	}
	started = time.Now()
	found, ok, err := client.FindPage(ctx, t.rt.Config.CloudID, t.rt.Auth, spaceID, page.Title)
	if err := t.finish(ctx, started, err); err != nil || !ok {
		return nil, false, err
	}
	return pageOutput(found, page.Space, true), true, nil
}

// pageComment adds a footer comment; reconciliation looks for the same text among recent comments.
type pageComment struct{}

func (pageComment) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	page, body := strings.TrimSpace(text(call, "page")), text(call, "text")
	if err := confluence.ValidComment(page, body); err != nil {
		return nil, classify(confluence.Type, err)
	}
	t, err := resolveConnection(ctx, call, confluence.Type)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	id, err := t.deps.connections.Confluence().AddComment(ctx, t.rt.Config.CloudID, t.rt.Auth, page, body)
	if err := t.finish(ctx, started, err); err != nil {
		return nil, err
	}
	return map[string]any{"pageId": page, "commentId": id, "reconciled": false}, nil
}

func (pageComment) Reconcile(ctx context.Context, call workflow.ActionCall) (any, bool, error) {
	page, body := strings.TrimSpace(text(call, "page")), text(call, "text")
	t, err := resolveConnection(ctx, call, confluence.Type)
	if err != nil {
		return nil, false, err
	}
	started := time.Now()
	id, found, err := t.deps.connections.Confluence().FindComment(ctx, t.rt.Config.CloudID, t.rt.Auth, page, body)
	if err := t.finish(ctx, started, err); err != nil || !found {
		return nil, false, err
	}
	return map[string]any{"pageId": page, "commentId": id, "reconciled": true}, true, nil
}

// recipients accepts a comma-separated string or a list of addresses.
func recipients(value any) []string {
	var raw []string
	switch v := value.(type) {
	case string:
		raw = strings.Split(v, ",")
	case []any:
		for _, item := range v {
			s, _ := item.(string)
			raw = append(raw, s)
		}
	}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	return out
}

// sendEmail sends a message with Gmail. Gmail has no idempotency key and the
// connection cannot read mail, so a send is never repeated automatically:
// every failure ends the node, and an attempt interrupted by a crash (whose
// outcome is unknown) is reported instead of sent again.
type sendEmail struct{}

func (sendEmail) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	message := gmail.Message{To: recipients(call.Params["to"]), Subject: text(call, "subject"), Body: text(call, "body")}
	if err := message.Validate(); err != nil {
		return nil, classify(gmail.Type, err)
	}
	t, err := resolveConnection(ctx, call, gmail.Type)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	id, err := t.deps.connections.Gmail().Send(ctx, t.rt.Auth, message, call.IdempotencyKey)
	if err := t.finish(ctx, started, err); err != nil {
		var action *workflow.ActionError
		if errors.As(err, &action) {
			if action.Uncertain {
				return nil, &workflow.ActionError{Code: "gmail_send_uncertain", Permanent: true}
			}
			return nil, &workflow.ActionError{Code: action.Code, Permanent: true}
		}
		return nil, err
	}
	return map[string]any{"messageId": id, "to": message.To, "from": t.rt.Config.Email}, nil
}

func (sendEmail) Reconcile(context.Context, workflow.ActionCall) (any, bool, error) {
	return nil, false, &workflow.ActionError{Code: "gmail_send_uncertain", Permanent: true}
}
