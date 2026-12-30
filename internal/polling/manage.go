package polling

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/usage"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

var (
	ErrNoPollingTrigger     = workflow.ValidationError("the version has no jira.trigger, core.schedule or core.webhook node")
	ErrPollingDisabled      = errors.New("polling disabled")
	ErrConfirmationRequired = errors.New("confirmation required")
	ErrSharedHistory        = workflow.ValidationError("processing existing issues needs a JQL scope no other active workflow uses")
)

// Manager exposes trigger activation and polling administration to the HTTP
// layer. engine is nil when no credential key is configured; schedules still work.
type Manager struct {
	pool   *pgxpool.Pool
	engine *Engine
	client *river.Client[pgx.Tx]
	// Limits caps the number of active workflows per workspace (ADR 0017).
	Limits quota.Limits
}

func NewManager(pool *pgxpool.Pool, engine *Engine, client *river.Client[pgx.Tx]) *Manager {
	return &Manager{pool: pool, engine: engine, client: client}
}

type Activation struct {
	WorkflowID string `json:"workflowId"`
	Version    int32  `json:"version"`
	// Kind is "polling", "schedule" or "webhook".
	Kind         string     `json:"kind"`
	StreamID     string     `json:"streamId,omitempty"`
	ConnectionID string     `json:"connectionId,omitempty"`
	JQL          string     `json:"jql,omitempty"`
	Events       []string   `json:"events,omitempty"`
	Fields       []string   `json:"fields,omitempty"`
	Interval     int32      `json:"interval,omitempty"`
	Cron         string     `json:"cron,omitempty"`
	TimeZone     string     `json:"timeZone,omitempty"`
	NextRunAt    *time.Time `json:"nextRunAt,omitempty"`
	IncludeSelf  bool       `json:"includeSelfChanges"`
	// WebhookPath is the receiving path with its secret token. It is returned
	// only when the token is created, because only its hash is stored (ADR 0026).
	WebhookPath    string     `json:"webhookPath,omitempty"`
	WebhookHint    string     `json:"webhookHint,omitempty"`
	LastReceivedAt *time.Time `json:"lastReceivedAt,omitempty"`
	StartsAt       time.Time  `json:"startsAt"`
	ActivatedAt    time.Time  `json:"activatedAt"`
}

func audit(ctx context.Context, q *dbsql.Queries, actor auth.Identity, id, action string) error {
	var resource pgtype.UUID
	if err := resource.Scan(id); err != nil {
		return err
	}
	return q.AuditResource(ctx, dbsql.AuditResourceParams{WorkspaceID: actor.WorkspaceID, ActorID: auth.UUID(actor.UserID), ResourceID: resource, Action: action})
}

type scheduleConfig struct {
	Cron     string `json:"cron"`
	TimeZone string `json:"timeZone"`
}

// scheduleOf returns the core.schedule node of a definition, if any.
func scheduleOf(definition json.RawMessage) (string, scheduleConfig, bool) {
	var doc struct {
		Nodes []struct {
			ID     string          `json:"id"`
			Type   string          `json:"type"`
			Config json.RawMessage `json:"config"`
		} `json:"nodes"`
	}
	if json.Unmarshal(definition, &doc) != nil {
		return "", scheduleConfig{}, false
	}
	for _, node := range doc.Nodes {
		if node.Type == schedule.TriggerType {
			var config scheduleConfig
			_ = json.Unmarshal(node.Config, &config)
			if config.TimeZone == "" {
				config.TimeZone = "UTC"
			}
			return node.ID, config, true
		}
	}
	return "", scheduleConfig{}, false
}

// webhookOf returns the core.webhook node of a definition, if any.
func webhookOf(definition json.RawMessage) (string, bool) {
	var doc struct {
		Nodes []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"nodes"`
	}
	if json.Unmarshal(definition, &doc) != nil {
		return "", false
	}
	for _, node := range doc.Nodes {
		if node.Type == webhook.TriggerType {
			return node.ID, true
		}
	}
	return "", false
}

// TriggerOf returns the jira.trigger node of a definition.
func TriggerOf(definition json.RawMessage) (string, integrations.TriggerConfig, error) {
	var doc struct {
		Nodes []struct {
			ID     string         `json:"id"`
			Type   string         `json:"type"`
			Config map[string]any `json:"config"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(definition, &doc); err != nil {
		return "", integrations.TriggerConfig{}, err
	}
	for _, node := range doc.Nodes {
		if node.Type == integrations.JiraTrigger {
			config, err := integrations.ParseTrigger(node.Config)
			return node.ID, config, err
		}
	}
	return "", integrations.TriggerConfig{}, ErrNoPollingTrigger
}

// Activate subscribes a published version to its shared polling stream.
// Processing existing issues requires explicit confirmation.
func (m *Manager) Activate(ctx context.Context, actor auth.Identity, workflowID string, version int32, confirmHistorical bool) (Activation, error) {
	var result Activation
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		row, err := q.GetWorkflowVersion(ctx, dbsql.GetWorkflowVersionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID, Version: version})
		if err != nil {
			return err
		}
		if err := workflow.Validate(row.Definition); err != nil {
			return err
		}
		if err := workflow.CheckVersionUse(ctx, q, actor, workflowID, version); err != nil {
			return err
		}
		if err := m.Limits.CheckActivation(ctx, q, actor.WorkspaceID, workflowID); err != nil {
			return err
		}
		if nodeID, sched, ok := scheduleOf(row.Definition); ok {
			result, err = activateSchedule(ctx, q, actor, workflowID, version, nodeID, sched)
			return err
		}
		if nodeID, ok := webhookOf(row.Definition); ok {
			result, err = activateWebhook(ctx, q, actor, workflowID, version, nodeID, false)
			return err
		}
		if m.engine == nil {
			return ErrPollingDisabled
		}
		nodeID, config, err := TriggerOf(row.Definition)
		if err != nil {
			return err
		}
		if time.Duration(config.Interval)*time.Second < m.engine.opts.MinInterval {
			return workflow.ValidationError("interval is shorter than the minimum allowed by the administrator")
		}
		if conn, err := q.GetConnection(ctx, dbsql.GetConnectionParams{WorkspaceID: actor.WorkspaceID, ID: config.ConnectionID}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return workflow.ValidationError("the trigger's connection does not exist in this workspace")
			}
			return err
		} else if conn.Connector != "jira" {
			return workflow.ValidationError("the trigger's connection is not a Jira connection")
		}
		historical := config.InitialSync == "start_from_date"
		if historical && !confirmHistorical {
			return ErrConfirmationRequired
		}
		startsAt := time.Now()
		if historical {
			startsAt = config.StartAt
		}
		previous, err := q.GetPollingSubscription(ctx, dbsql.GetPollingSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		stream, err := q.UpsertPollingStream(ctx, dbsql.UpsertPollingStreamParams{
			WorkspaceID: actor.WorkspaceID, ConnectionID: config.ConnectionID, ScopeJql: config.JQL,
			IntervalSeconds: config.Interval, StartedAt: timestamp(startsAt),
		})
		if err != nil {
			return err
		}
		if historical {
			others, err := q.CountOtherSubscriptions(ctx, dbsql.CountOtherSubscriptionsParams{StreamID: stream.ID, WorkflowID: workflowID})
			if err != nil {
				return err
			}
			if others > 0 {
				return ErrSharedHistory
			}
			// Forget earlier observations so that every issue changed since startAt is reported.
			if err := q.DeleteStreamSnapshots(ctx, stream.ID); err != nil {
				return err
			}
		}
		fields := config.Fields
		if fields == nil {
			fields = []string{}
		}
		if err := q.UpsertPollingSubscription(ctx, dbsql.UpsertPollingSubscriptionParams{
			WorkflowID: workflowID, WorkspaceID: actor.WorkspaceID, Version: version, StreamID: stream.ID, NodeID: nodeID,
			EventTypes: config.Events, Fields: fields, IntervalSeconds: config.Interval, StartsAt: timestamp(startsAt),
			ActivatedBy: actor.UserID, IncludeSelf: config.IncludeSelf,
		}); err != nil {
			return err
		}
		// A workflow has one active trigger.
		if _, err := q.DeleteScheduleSubscription(ctx, dbsql.DeleteScheduleSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID}); err != nil {
			return err
		}
		if _, err := q.DeleteWebhookSubscription(ctx, dbsql.DeleteWebhookSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID}); err != nil {
			return err
		}
		if previous.StreamID != "" && previous.StreamID != stream.ID {
			if err := q.RefreshStreamInterval(ctx, previous.StreamID); err != nil {
				return err
			}
		}
		if err := q.RefreshStreamInterval(ctx, stream.ID); err != nil {
			return err
		}
		result = Activation{
			WorkflowID: workflowID, Version: version, Kind: "polling", StreamID: stream.ID, ConnectionID: config.ConnectionID, JQL: config.JQL,
			Events: config.Events, Fields: fields, Interval: config.Interval, IncludeSelf: config.IncludeSelf, StartsAt: startsAt, ActivatedAt: time.Now(),
		}
		return audit(ctx, q, actor, workflowID, "workflow.activated")
	})
	if err == nil {
		m.wake(ctx)
	}
	return result, err
}

// dropPolling removes a workflow's polling subscription, if any, and
// recomputes its stream's interval.
func dropPolling(ctx context.Context, q *dbsql.Queries, actor auth.Identity, workflowID string) error {
	previous, err := q.GetPollingSubscription(ctx, dbsql.GetPollingSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := q.DeletePollingSubscription(ctx, dbsql.DeletePollingSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID}); err != nil {
		return err
	}
	return q.RefreshStreamInterval(ctx, previous.StreamID)
}

func activateSchedule(ctx context.Context, q *dbsql.Queries, actor auth.Identity, workflowID string, version int32, nodeID string, config scheduleConfig) (Activation, error) {
	next, err := schedule.Next(config.Cron, config.TimeZone, time.Now())
	if err != nil {
		return Activation{}, workflow.ValidationError(err.Error())
	}
	if err := dropPolling(ctx, q, actor, workflowID); err != nil {
		return Activation{}, err
	}
	if _, err := q.DeleteWebhookSubscription(ctx, dbsql.DeleteWebhookSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID}); err != nil {
		return Activation{}, err
	}
	row, err := q.UpsertScheduleSubscription(ctx, dbsql.UpsertScheduleSubscriptionParams{
		WorkflowID: workflowID, WorkspaceID: actor.WorkspaceID, Version: version, NodeID: nodeID, Cron: config.Cron,
		TimeZone: config.TimeZone, NextRunAt: timestamp(next), ActivatedBy: actor.UserID,
	})
	if err != nil {
		return Activation{}, err
	}
	if err := audit(ctx, q, actor, workflowID, "workflow.activated"); err != nil {
		return Activation{}, err
	}
	return scheduleActivation(row), nil
}

func scheduleActivation(row dbsql.ScheduleSubscription) Activation {
	next := row.NextRunAt.Time
	return Activation{WorkflowID: row.WorkflowID, Version: row.Version, Kind: "schedule", Cron: row.Cron, TimeZone: row.TimeZone,
		NextRunAt: &next, StartsAt: row.ActivatedAt.Time, ActivatedAt: row.ActivatedAt.Time}
}

// activateWebhook binds the version to the workflow's webhook URL. The token
// is kept across versions; rotate replaces it. The path is returned only when
// a token was issued.
func activateWebhook(ctx context.Context, q *dbsql.Queries, actor auth.Identity, workflowID string, version int32, nodeID string, rotate bool) (Activation, error) {
	if err := dropPolling(ctx, q, actor, workflowID); err != nil {
		return Activation{}, err
	}
	if _, err := q.DeleteScheduleSubscription(ctx, dbsql.DeleteScheduleSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID}); err != nil {
		return Activation{}, err
	}
	token, hash, hint := webhook.NewToken()
	row, err := q.UpsertWebhookSubscription(ctx, dbsql.UpsertWebhookSubscriptionParams{
		WorkflowID: workflowID, WorkspaceID: actor.WorkspaceID, Version: version, NodeID: nodeID,
		TokenHash: hash, TokenHint: hint, ActivatedBy: actor.UserID, Rotate: rotate,
	})
	if err != nil {
		return Activation{}, err
	}
	action := "workflow.activated"
	if rotate {
		action = "workflow.webhook_rotated"
	}
	if err := audit(ctx, q, actor, workflowID, action); err != nil {
		return Activation{}, err
	}
	result := webhookActivation(dbsql.WebhookSubscription{
		WorkflowID: row.WorkflowID, Version: row.Version, TokenHint: row.TokenHint, ActivatedAt: row.ActivatedAt, LastReceivedAt: row.LastReceivedAt,
	})
	if row.TokenIssued {
		result.WebhookPath = webhook.PathPrefix + token
	}
	return result, nil
}

func webhookActivation(row dbsql.WebhookSubscription) Activation {
	a := Activation{WorkflowID: row.WorkflowID, Version: row.Version, Kind: "webhook", WebhookHint: row.TokenHint,
		StartsAt: row.ActivatedAt.Time, ActivatedAt: row.ActivatedAt.Time}
	if row.LastReceivedAt.Valid {
		a.LastReceivedAt = &row.LastReceivedAt.Time
	}
	return a
}

// RotateWebhook replaces the URL token of an active webhook trigger; the old
// URL stops working at once.
func (m *Manager) RotateWebhook(ctx context.Context, actor auth.Identity, workflowID string) (Activation, error) {
	var result Activation
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		sub, err := q.GetWebhookSubscription(ctx, dbsql.GetWebhookSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID})
		if err != nil {
			return err
		}
		// The new URL starts the active version, which may lack the approval step
		// or contain an agent task that no administrator published.
		if err := workflow.CheckVersionUse(ctx, q, actor, workflowID, sub.Version); err != nil {
			return err
		}
		result, err = activateWebhook(ctx, q, actor, workflowID, sub.Version, sub.NodeID, true)
		return err
	})
	return result, err
}

// wake runs the dispatcher now instead of waiting for its next period.
func (m *Manager) wake(ctx context.Context) {
	if m.client != nil && m.engine != nil {
		_, _ = m.client.Insert(ctx, DispatchArgs{}, nil)
	}
}

func (m *Manager) Deactivate(ctx context.Context, actor auth.Identity, workflowID string) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		scheduled, err := q.DeleteScheduleSubscription(ctx, dbsql.DeleteScheduleSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID})
		if err != nil {
			return err
		}
		hooked, err := q.DeleteWebhookSubscription(ctx, dbsql.DeleteWebhookSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID})
		if err != nil {
			return err
		}
		scheduled += hooked
		previous, err := q.GetPollingSubscription(ctx, dbsql.GetPollingSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID})
		if errors.Is(err, pgx.ErrNoRows) && scheduled > 0 {
			return audit(ctx, q, actor, workflowID, "workflow.deactivated")
		}
		if err != nil {
			return err
		}
		if _, err := q.DeletePollingSubscription(ctx, dbsql.DeletePollingSubscriptionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: workflowID}); err != nil {
			return err
		}
		if err := q.RefreshStreamInterval(ctx, previous.StreamID); err != nil {
			return err
		}
		return audit(ctx, q, actor, workflowID, "workflow.deactivated")
	})
}

// Activation returns the active trigger of a workflow, nil while it is inactive.
func (m *Manager) Activation(ctx context.Context, workspace, workflowID string) (*Activation, error) {
	q := dbsql.New(m.pool)
	if scheduled, err := q.GetScheduleSubscription(ctx, dbsql.GetScheduleSubscriptionParams{WorkspaceID: workspace, WorkflowID: workflowID}); err == nil {
		active := scheduleActivation(scheduled)
		return &active, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if hooked, err := q.GetWebhookSubscription(ctx, dbsql.GetWebhookSubscriptionParams{WorkspaceID: workspace, WorkflowID: workflowID}); err == nil {
		active := webhookActivation(hooked)
		return &active, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	row, err := q.GetPollingSubscription(ctx, dbsql.GetPollingSubscriptionParams{WorkspaceID: workspace, WorkflowID: workflowID})
	if errors.Is(err, pgx.ErrNoRows) {
		// Inactive is a normal state; only an unknown workflow is an error.
		_, err = q.GetWorkflow(ctx, dbsql.GetWorkflowParams{WorkspaceID: workspace, ID: workflowID})
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	return &Activation{
		WorkflowID: row.WorkflowID, Version: row.Version, Kind: "polling", StreamID: row.StreamID, ConnectionID: row.ConnectionID, JQL: row.ScopeJql,
		Events: row.EventTypes, Fields: row.Fields, Interval: row.IntervalSeconds, IncludeSelf: row.IncludeSelf, StartsAt: row.StartsAt.Time, ActivatedAt: row.ActivatedAt.Time,
	}, nil
}

// Preview runs a JQL scope for the Test Trigger feature without starting a workflow.
func (m *Manager) Preview(ctx context.Context, workspace, connectionID, jql string) (json.RawMessage, error) {
	if m.engine == nil {
		return nil, ErrPollingDisabled
	}
	rt, err := m.engine.connections.Resolve(ctx, connectionID)
	if err == nil && (rt.Workspace != workspace || rt.Connector != "jira") {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	started := time.Now()
	data, err := m.engine.connections.Jira().Preview(ctx, rt.Config, rt.Auth, jql)
	m.engine.connections.Observe(ctx, connectionID, usage.Polling, started, err)
	return data, err
}

type Stream struct {
	ID                  string     `json:"id"`
	ConnectionID        string     `json:"connectionId"`
	ConnectionName      string     `json:"connectionName"`
	JQL                 string     `json:"jql"`
	Interval            int32      `json:"interval"`
	Status              string     `json:"status"`
	StartedAt           time.Time  `json:"startedAt"`
	Checkpoint          *time.Time `json:"checkpoint,omitempty"`
	NextPollAt          time.Time  `json:"nextPollAt"`
	LastPollAt          *time.Time `json:"lastPollAt,omitempty"`
	LastSuccessAt       *time.Time `json:"lastSuccessAt,omitempty"`
	LastError           string     `json:"lastError,omitempty"`
	ConsecutiveFailures int32      `json:"consecutiveFailures"`
	EventsDetected      int64      `json:"eventsDetected"`
	APIRequests         int64      `json:"apiRequests"`
	FailedRequests      int64      `json:"failedRequests"`
	Subscriptions       int32      `json:"subscriptions"`
}

type Run struct {
	StartedAt   time.Time `json:"startedAt"`
	FinishedAt  time.Time `json:"finishedAt"`
	WindowStart time.Time `json:"windowStart"`
	WindowEnd   time.Time `json:"windowEnd"`
	Status      string    `json:"status"`
	Issues      int32     `json:"issues"`
	Events      int32     `json:"events"`
	Requests    int32     `json:"requests"`
	Error       string    `json:"error,omitempty"`
}

func optional(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func (m *Manager) Streams(ctx context.Context, workspace string) ([]Stream, error) {
	rows, err := dbsql.New(m.pool).ListPollingStreams(ctx, workspace)
	result := make([]Stream, 0, len(rows))
	for _, r := range rows {
		result = append(result, Stream{
			ID: r.ID, ConnectionID: r.ConnectionID, ConnectionName: r.ConnectionName, JQL: r.ScopeJql, Interval: r.IntervalSeconds,
			Status: r.Status, StartedAt: r.StartedAt.Time, Checkpoint: optional(r.Checkpoint), NextPollAt: r.NextPollAt.Time,
			LastPollAt: optional(r.LastPollAt), LastSuccessAt: optional(r.LastSuccessAt), LastError: r.LastError,
			ConsecutiveFailures: r.ConsecutiveFailures, EventsDetected: r.EventsDetected, APIRequests: r.ApiRequests,
			FailedRequests: r.FailedRequests, Subscriptions: r.Subscriptions,
		})
	}
	return result, err
}

func (m *Manager) Runs(ctx context.Context, workspace, stream string) ([]Run, error) {
	rows, err := dbsql.New(m.pool).ListPollingRuns(ctx, dbsql.ListPollingRunsParams{WorkspaceID: workspace, StreamID: stream})
	result := make([]Run, 0, len(rows))
	for _, r := range rows {
		result = append(result, Run{r.StartedAt.Time, r.FinishedAt.Time, r.WindowStart.Time, r.WindowEnd.Time, r.Status, r.Issues, r.Events, r.Requests, r.Error})
	}
	return result, err
}

func (m *Manager) SetEnabled(ctx context.Context, actor auth.Identity, stream string, enabled bool) error {
	status, action := "paused", "polling.disabled"
	if enabled {
		status, action = "active", "polling.enabled"
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		affected, err := q.SetStreamStatus(ctx, dbsql.SetStreamStatusParams{WorkspaceID: actor.WorkspaceID, ID: stream, Status: status})
		if err != nil {
			return err
		}
		if affected == 0 {
			return pgx.ErrNoRows
		}
		return audit(ctx, q, actor, stream, action)
	})
}

func (m *Manager) PollNow(ctx context.Context, actor auth.Identity, stream string) error {
	affected, err := dbsql.New(m.pool).PollStreamNow(ctx, dbsql.PollStreamNowParams{WorkspaceID: actor.WorkspaceID, ID: stream})
	if err != nil {
		return err
	}
	if affected == 0 {
		return pgx.ErrNoRows
	}
	m.wake(ctx)
	return nil
}

// PollingEnabled reports whether a credential key is configured.
func (m *Manager) PollingEnabled() bool { return m.engine != nil }

// ResetCheckpoint rewinds a stream. Changes after the checkpoint are detected
// again and may start workflows, so the caller must confirm explicitly.
func (m *Manager) ResetCheckpoint(ctx context.Context, actor auth.Identity, stream string, checkpoint time.Time, confirm bool) error {
	if !confirm {
		return ErrConfirmationRequired
	}
	if checkpoint.After(time.Now()) || time.Since(checkpoint) > 30*24*time.Hour {
		return workflow.ValidationError("checkpoint must be within the last 30 days")
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		exists, err := q.StreamExists(ctx, dbsql.StreamExistsParams{WorkspaceID: actor.WorkspaceID, ID: stream})
		if err != nil {
			return err
		}
		if !exists {
			return pgx.ErrNoRows
		}
		if _, err := q.ResetStreamCheckpoint(ctx, dbsql.ResetStreamCheckpointParams{WorkspaceID: actor.WorkspaceID, ID: stream, Checkpoint: timestamp(checkpoint)}); err != nil {
			return err
		}
		return audit(ctx, q, actor, stream, "polling.checkpoint_reset")
	})
}

type EventRecord struct {
	ID               string          `json:"id"`
	ConnectionID     string          `json:"connectionId,omitempty"`
	Connector        string          `json:"connector"`
	Source           string          `json:"source"`
	Type             string          `json:"type"`
	ResourceID       string          `json:"resourceId"`
	ResourceKey      string          `json:"resourceKey"`
	OccurredAt       time.Time       `json:"occurredAt"`
	ReceivedAt       time.Time       `json:"receivedAt"`
	DeduplicationKey string          `json:"deduplicationKey"`
	Changes          json.RawMessage `json:"changes"`
	// Origin is "brightflow" for changes caused by BrightFlow's own actions.
	Origin     string `json:"origin"`
	Deliveries int32  `json:"deliveries"`
	Suppressed int32  `json:"suppressed"`
}

func (m *Manager) Events(ctx context.Context, workspace, connectionID string) ([]EventRecord, error) {
	var filter pgtype.UUID
	if connectionID != "" {
		if err := filter.Scan(connectionID); err != nil {
			return nil, err
		}
	}
	rows, err := dbsql.New(m.pool).ListEvents(ctx, dbsql.ListEventsParams{WorkspaceID: workspace, ConnectionID: filter})
	result := make([]EventRecord, 0, len(rows))
	for _, row := range rows {
		connection, _ := row.ConnectionID.Value()
		id, _ := connection.(string)
		result = append(result, EventRecord{
			ID: row.ID, ConnectionID: id, Connector: row.Connector, Source: row.Source, Type: row.Type,
			ResourceID: row.ResourceID, ResourceKey: row.ResourceKey, OccurredAt: row.OccurredAt.Time,
			ReceivedAt: row.ReceivedAt.Time, DeduplicationKey: row.DeduplicationKey, Changes: row.Changes, Origin: row.Origin,
			Deliveries: row.Deliveries, Suppressed: row.Suppressed,
		})
	}
	return result, err
}

type UsageRow struct {
	ConnectionID   string `json:"connectionId"`
	ConnectionName string `json:"connectionName"`
	Connector      string `json:"connector"`
	Kind           string `json:"kind"`
	Requests       int64  `json:"requests"`
	Failures       int64  `json:"failures"`
	RateLimited    int64  `json:"rateLimited"`
	AverageMs      int64  `json:"averageMs"`
}

func (m *Manager) Usage(ctx context.Context, workspace string, hours int32) ([]UsageRow, error) {
	rows, err := dbsql.New(m.pool).APIUsage(ctx, dbsql.APIUsageParams{WorkspaceID: workspace, Hours: hours})
	result := make([]UsageRow, 0, len(rows))
	for _, row := range rows {
		average := int64(0)
		if row.Requests > 0 {
			average = row.TotalMs / row.Requests
		}
		result = append(result, UsageRow{row.ConnectionID, row.ConnectionName, row.Connector, row.Kind, row.Requests, row.Failures, row.RateLimited, average})
	}
	return result, err
}

// Supported event types for the editor and documentation.
func EventTypes() []string {
	types := []string{}
	for _, t := range (jira.Connector{}).Descriptor().EventTypes {
		types = append(types, t.Type)
	}
	return slices.Clip(types)
}
