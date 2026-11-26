package jira

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

const (
	EventIssueCreated      = "jira.issue.created"
	EventIssueUpdated      = "jira.issue.updated"
	EventIssueTransitioned = "jira.issue.transitioned"

	jiraTime   = "2006-01-02T15:04:05.000-0700"
	jqlMinute  = "2006/01/02 15:04"
	maxScope   = 2000
	maxPageMax = 100
)

// BaseFields are always requested so that events carry a useful payload and
// the supported field-change triggers can be evaluated.
var BaseFields = []string{
	"summary", "status", "assignee", "reporter", "priority", "labels", "resolution", "duedate",
	"components", "fixVersions", "versions", "issuetype", "project", "description", "created", "updated",
}

// Fields that change on every edit or carry no business meaning are not diffed.
var untracked = map[string]bool{"updated": true, "created": true, "lastViewed": true, "project": true}

var customField = regexp.MustCompile(`^customfield_[0-9]{1,10}$`)
var orderBy = regexp.MustCompile(`(?i)\border\s+by\b`)

// ValidField reports whether a field ID may be requested for change detection.
func ValidField(id string) bool {
	return slices.Contains(BaseFields, id) || customField.MatchString(id)
}

// ValidScope checks a stream's JQL scope. The poller appends the time window and ordering.
func ValidScope(jql string) error {
	jql = strings.TrimSpace(jql)
	if jql == "" || len(jql) > maxScope || strings.ContainsAny(jql, "\x00\r\n") || orderBy.MatchString(jql) {
		return ErrInput("invalid_jql_scope")
	}
	return nil
}

type Connector struct{ Client *Client }

func (Connector) Descriptor() connector.Descriptor {
	limitation := "Detected by comparing snapshots between polls. Several changes to the same field between two polls appear as one change; deleted issues are not detected."
	return connector.Descriptor{
		Type: "jira",
		Name: "Jira",
		AuthMethods: []connector.AuthMethod{
			{Type: OAuthClientCredentials, Support: connector.PendingVerification, Note: "Service account OAuth 2.0 (2LO). Atlassian has not confirmed use by distributed third-party products."},
			{Type: OAuthAuthorizationCode, Support: connector.PendingVerification, Note: "Jira Data Center 8.22+: OAuth 2.0 incoming application link (authorization code with PKCE). Not yet verified against a live Data Center instance. Jira Cloud OAuth 2.0 (3LO) is not offered: it requires a vendor-owned distributable app."},
			{Type: APIToken, Support: connector.InternalUseOnly, Note: "Atlassian does not allow third-party products to collect API tokens."},
			{Type: ScopedToken, Support: connector.InternalUseOnly},
			{Type: ServiceAccount, Support: connector.InternalUseOnly},
		},
		Capabilities: []connector.Capability{
			connector.CapAuthentication, connector.CapConnectionTest, connector.CapMetadata,
			connector.CapPollingTriggers, connector.CapSearchActions, connector.CapWriteActions, connector.CapNormalization,
		},
		EventTypes: []connector.EventType{
			{Type: EventIssueCreated, Sources: []string{"polling"}},
			{Type: EventIssueUpdated, Sources: []string{"polling"}, Limitations: limitation},
			{Type: EventIssueTransitioned, Sources: []string{"polling"}, Limitations: limitation},
		},
	}
}

// ParseTime reads Jira's timestamp format.
func ParseTime(value string) (time.Time, error) {
	return time.Parse(jiraTime, value)
}

// WindowJQL builds the incremental query. JQL date literals have minute
// precision and use the calling account's time zone, so the bounds are widened
// to whole minutes and exact filtering happens on the issue's updated field.
func WindowJQL(scope string, start, end time.Time, zone *time.Location) string {
	if zone == nil {
		zone = time.UTC
	}
	from := start.In(zone).Truncate(time.Minute)
	to := end.In(zone).Truncate(time.Minute).Add(time.Minute)
	return fmt.Sprintf(`(%s) AND updated >= "%s" AND updated <= "%s" ORDER BY updated ASC, key ASC`,
		strings.TrimSpace(scope), from.Format(jqlMinute), to.Format(jqlMinute))
}

// PollPage requests one page of issues updated inside the window.
func (c *Client) PollPage(ctx context.Context, config Config, auth connector.AuthProvider, request connector.PollRequest) (connector.PollPage, error) {
	if err := ValidScope(request.Scope); err != nil {
		return connector.PollPage{}, err
	}
	size := request.PageSize
	if size <= 0 || size > maxPageMax {
		size = maxPageMax
	}
	body := map[string]any{
		"jql":        WindowJQL(request.Scope, request.WindowStart, request.WindowEnd, request.TimeZone),
		"maxResults": size,
		"fields":     request.Fields,
	}
	if request.PageToken != "" {
		body["nextPageToken"] = request.PageToken
	}
	data, err := c.search(ctx, config, auth, body)
	if err != nil {
		return connector.PollPage{}, err
	}
	var response struct {
		Issues []struct {
			ID     string                     `json:"id"`
			Key    string                     `json:"key"`
			Fields map[string]json.RawMessage `json:"fields"`
		} `json:"issues"`
		NextPageToken string `json:"nextPageToken"`
		IsLast        *bool  `json:"isLast"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return connector.PollPage{}, &UpstreamError{Status: 200}
	}
	page := connector.PollPage{Resources: make([]connector.Resource, 0, len(response.Issues))}
	if response.IsLast == nil || !*response.IsLast {
		page.NextPageToken = response.NextPageToken
	}
	for _, issue := range response.Issues {
		if !numericID.MatchString(issue.ID) || !issueID.MatchString(issue.Key) {
			return connector.PollPage{}, &UpstreamError{Status: 200}
		}
		var created, updated string
		_ = json.Unmarshal(issue.Fields["created"], &created)
		_ = json.Unmarshal(issue.Fields["updated"], &updated)
		createdAt, err1 := ParseTime(created)
		updatedAt, err2 := ParseTime(updated)
		if err1 != nil || err2 != nil {
			return connector.PollPage{}, &UpstreamError{Status: 200}
		}
		raw, _ := json.Marshal(map[string]any{"id": issue.ID, "key": issue.Key, "fields": issue.Fields})
		page.Resources = append(page.Resources, connector.Resource{
			ID: issue.ID, Key: issue.Key, CreatedAt: createdAt, UpdatedAt: updatedAt, Fields: issue.Fields, Raw: raw,
		})
	}
	return page, nil
}

// Normalizer converts issue observations into unified events.
type Normalizer struct {
	// Tenant identifies the Jira site in deduplication keys (cloud ID or host).
	Tenant string
}

// Reduce keeps the identifying parts of a field value so that snapshots stay
// small and comparisons ignore volatile metadata such as avatar URLs.
func Reduce(value json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 {
		return json.RawMessage("null")
	}
	var decoded any
	if json.Unmarshal(trimmed, &decoded) != nil {
		return json.RawMessage("null")
	}
	out, _ := json.Marshal(reduce(decoded))
	return out
}

func reduce(value any) any {
	switch v := value.(type) {
	case map[string]any:
		if v["type"] == "doc" {
			// Atlassian Document Format: compare by text content and a hash.
			text := strings.TrimSpace(adfText(v))
			sum := sha256.Sum256([]byte(text))
			if len(text) > 2000 {
				text = text[:2000]
			}
			return map[string]any{"text": text, "sha256": hex.EncodeToString(sum[:])}
		}
		kept := map[string]any{}
		for _, key := range []string{"id", "key", "name", "value", "displayName", "accountId", "emailAddress"} {
			if item, ok := v[key]; ok {
				kept[key] = item
			}
		}
		if len(kept) == 0 {
			return v
		}
		return kept
	case []any:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = reduce(item)
		}
		return items
	}
	return value
}

func adfText(node map[string]any) string {
	var b strings.Builder
	if text, ok := node["text"].(string); ok {
		b.WriteString(text)
	}
	if children, ok := node["content"].([]any); ok {
		for _, child := range children {
			if m, ok := child.(map[string]any); ok {
				b.WriteString(adfText(m))
			}
		}
		if node["type"] == "paragraph" {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// Snapshot reduces all fields of an observation.
func Snapshot(fields map[string]json.RawMessage) map[string]json.RawMessage {
	reduced := make(map[string]json.RawMessage, len(fields))
	for id, value := range fields {
		reduced[id] = Reduce(value)
	}
	return reduced
}

func (n Normalizer) key(resource *connector.Resource, kind string, at time.Time) string {
	if kind == "created" {
		return fmt.Sprintf("jira:%s:issue:%s:created", n.Tenant, resource.ID)
	}
	return fmt.Sprintf("jira:%s:issue:%s:%s:%s", n.Tenant, resource.ID, kind, strconv.FormatInt(at.UnixMilli(), 10))
}

// Normalize implements connector.EventNormalizer. previous holds reduced fields.
func (n Normalizer) Normalize(previous, current *connector.Resource, streamStart time.Time) []connector.Event {
	event := func(kind, typ string, changes []connector.Change) connector.Event {
		occurred := current.UpdatedAt
		if typ == EventIssueCreated {
			occurred = current.CreatedAt
		}
		if changes == nil {
			changes = []connector.Change{}
		}
		return connector.Event{
			SchemaVersion: connector.EventSchemaVersion, Connector: "jira", Source: "polling", Type: typ,
			ResourceID: current.ID, ResourceKey: current.Key, OccurredAt: occurred,
			DeduplicationKey: n.key(current, kind, current.UpdatedAt), Payload: current.Raw, Changes: changes,
		}
	}
	if previous == nil {
		switch {
		case !current.CreatedAt.Before(streamStart):
			return []connector.Event{event("created", EventIssueCreated, nil)}
		case current.UpdatedAt.After(streamStart):
			// First observation of an older issue: the previous values are unknown.
			return []connector.Event{event("updated", EventIssueUpdated, nil)}
		}
		return nil
	}
	if !current.UpdatedAt.After(previous.UpdatedAt) {
		return nil
	}
	reduced := Snapshot(current.Fields)
	ids := make([]string, 0, len(reduced))
	for id := range reduced {
		ids = append(ids, id)
	}
	for id := range previous.Fields {
		if _, ok := reduced[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var changes []connector.Change
	statusChanged := false
	at := current.UpdatedAt
	for _, id := range ids {
		if untracked[id] {
			continue
		}
		stored, after := previous.Fields[id], reduced[id]
		if stored == nil {
			// Newly requested fields have no previous value; do not report them as changed.
			continue
		}
		// Snapshots come back from PostgreSQL with different whitespace and key
		// order; compare canonical encodings, never raw bytes.
		before := Reduce(stored)
		if after == nil {
			after = json.RawMessage("null")
		}
		if !bytes.Equal(before, after) {
			changes = append(changes, connector.Change{FieldID: id, From: before, To: after, At: &at})
			statusChanged = statusChanged || id == "status"
		}
	}
	events := []connector.Event{event("updated", EventIssueUpdated, changes)}
	if statusChanged {
		events = append(events, event("transitioned", EventIssueTransitioned, changes))
	}
	return events
}

// Preview returns an approximate match count and a few recent issues for a JQL scope.
func (c *Client) Preview(ctx context.Context, config Config, auth connector.AuthProvider, scope string) (json.RawMessage, error) {
	if err := ValidScope(scope); err != nil {
		return nil, err
	}
	count, err := c.count(ctx, config, auth, scope)
	if err != nil {
		return nil, err
	}
	sample, err := c.search(ctx, config, auth, map[string]any{
		"jql": strings.TrimSpace(scope) + " ORDER BY updated DESC", "maxResults": 5, "fields": []string{"summary", "status", "updated"},
	})
	if err != nil {
		return nil, err
	}
	var counted struct {
		Count *int64 `json:"count"`
	}
	var issues struct {
		Issues []struct {
			Key    string `json:"key"`
			Fields struct {
				Summary string `json:"summary"`
				Updated string `json:"updated"`
				Status  struct {
					Name string `json:"name"`
				} `json:"status"`
			} `json:"fields"`
		} `json:"issues"`
	}
	if json.Unmarshal(count, &counted) != nil || json.Unmarshal(sample, &issues) != nil {
		return nil, &UpstreamError{Status: 200}
	}
	type item struct {
		Key     string `json:"key"`
		Summary string `json:"summary"`
		Status  string `json:"status"`
		Updated string `json:"updated"`
	}
	items := make([]item, 0, len(issues.Issues))
	for _, issue := range issues.Issues {
		items = append(items, item{issue.Key, issue.Fields.Summary, issue.Fields.Status.Name, issue.Fields.Updated})
	}
	return json.Marshal(map[string]any{"approximateCount": counted.Count, "sample": items})
}
