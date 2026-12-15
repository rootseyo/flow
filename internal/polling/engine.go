// Package polling collects changes from external systems without inbound
// network access. Workflows subscribe to shared streams; each stream is polled
// by one worker at a time under a lease, and its events, snapshots, routed
// executions and checkpoint commit in a single transaction.
package polling

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/usage"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

const Queue = "polling"

type Options struct {
	// Overlap re-reads the end of the previous window to tolerate search index delay.
	Overlap time.Duration
	// Lease bounds how long one poll may hold a stream.
	Lease time.Duration
	// MaxPages limits one run; the rest is read on the next run.
	MaxPages int
	PageSize int
	// Limits caps routed executions per workspace and month (ADR 0017).
	Limits quota.Limits
	// MinInterval is the shortest interval an administrator allows.
	MinInterval time.Duration
	// MaxBackoff caps the delay after repeated failures.
	MaxBackoff time.Duration
	// LoopLimit stops a workflow after this many runs for one resource within
	// LoopWindow, so that workflows reacting to each other cannot run forever.
	LoopLimit  int
	LoopWindow time.Duration
}

func DefaultOptions() Options {
	return Options{Overlap: 2 * time.Minute, Lease: 5 * time.Minute, MaxPages: 20, PageSize: 100, MinInterval: time.Minute, MaxBackoff: time.Hour,
		LoopLimit: 20, LoopWindow: 10 * time.Minute}
}

type Engine struct {
	pool        *pgxpool.Pool
	connections *connection.Service
	opts        Options
	now         func() time.Time
}

func New(pool *pgxpool.Pool, connections *connection.Service, opts Options) *Engine {
	return &Engine{pool: pool, connections: connections, opts: opts, now: time.Now}
}

func (e *Engine) Options() Options { return e.opts }

// DispatchArgs is the periodic job that leases due streams.
type DispatchArgs struct{}

func (DispatchArgs) Kind() string { return "polling.dispatch" }
func (DispatchArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: 1}
}

// PollArgs polls one leased stream.
type PollArgs struct {
	StreamID string `json:"streamId"`
	Lease    string `json:"lease"`
}

func (PollArgs) Kind() string { return "polling.stream" }

// Poll failures are handled by the stream's own backoff, not by job retries.
func (PollArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: 1}
}

type DispatchWorker struct {
	river.WorkerDefaults[DispatchArgs]
	Engine *Engine
}

func (w *DispatchWorker) Work(ctx context.Context, _ *river.Job[DispatchArgs]) error {
	return w.Engine.Dispatch(ctx, river.ClientFromContext[pgx.Tx](ctx))
}

type PollWorker struct {
	river.WorkerDefaults[PollArgs]
	Engine *Engine
}

func (w *PollWorker) Timeout(*river.Job[PollArgs]) time.Duration { return w.Engine.opts.Lease }

func (w *PollWorker) Work(ctx context.Context, job *river.Job[PollArgs]) error {
	return w.Engine.Poll(ctx, river.ClientFromContext[pgx.Tx](ctx), job.Args)
}

// Dispatch leases due streams and enqueues their polls in the same transaction.
func (e *Engine) Dispatch(ctx context.Context, client *river.Client[pgx.Tx]) error {
	return pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		claimed, err := dbsql.New(tx).ClaimDueStreams(ctx, dbsql.ClaimDueStreamsParams{
			LeaseSeconds: int32(e.opts.Lease.Seconds()), MaxStreams: 50,
		})
		if err != nil || len(claimed) == 0 {
			return err
		}
		jobs := make([]river.InsertManyParams, 0, len(claimed))
		for _, stream := range claimed {
			jobs = append(jobs, river.InsertManyParams{Args: PollArgs{StreamID: stream.ID, Lease: uuidString(stream.LeaseToken)}})
		}
		_, err = client.InsertManyTx(ctx, tx, jobs)
		return err
	})
}

func uuidString(id pgtype.UUID) string {
	value, _ := id.Value()
	text, _ := value.(string)
	return text
}

type run struct {
	stream    dbsql.GetLeasedStreamRow
	rt        connection.Runtime
	started   time.Time
	start     time.Time
	end       time.Time
	requests  int
	resources []connector.Resource
	truncated bool
	// feedback holds signals from this run's requests, such as Jira's quota warning.
	feedback *connector.Feedback
}

// Poll reads one window of a leased stream and commits its results atomically.
func (e *Engine) Poll(ctx context.Context, client *river.Client[pgx.Tx], args PollArgs) error {
	var lease pgtype.UUID
	if err := lease.Scan(args.Lease); err != nil {
		return err
	}
	stream, err := dbsql.New(e.pool).GetLeasedStream(ctx, dbsql.GetLeasedStreamParams{ID: args.StreamID, LeaseToken: lease})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // The lease expired or the stream was removed.
	}
	if err != nil {
		return err
	}
	ctx, feedback := connector.WithFeedback(ctx)
	r := &run{stream: stream, started: e.now(), feedback: feedback}
	r.end = r.started
	checkpoint := stream.StartedAt.Time
	if stream.Checkpoint.Valid {
		checkpoint = stream.Checkpoint.Time
	}
	r.start = checkpoint.Add(-e.opts.Overlap)
	if err := e.fetch(ctx, r); err != nil {
		return e.fail(ctx, r, lease, err)
	}
	if err := e.commit(ctx, client, r, lease, checkpoint); err != nil {
		return e.fail(ctx, r, lease, err)
	}
	return nil
}

func (e *Engine) fetch(ctx context.Context, r *run) error {
	rt, err := e.connections.Resolve(ctx, r.stream.ConnectionID)
	if err != nil {
		return err
	}
	r.rt = rt
	fields, err := dbsql.New(e.pool).StreamFields(ctx, r.stream.ID)
	if err != nil {
		return err
	}
	requested := slices.Clone(jira.BaseFields)
	for _, field := range fields {
		if jira.ValidField(field) && !slices.Contains(requested, field) {
			requested = append(requested, field)
		}
	}
	token := ""
	for page := 0; ; page++ {
		if page == e.opts.MaxPages {
			r.truncated = true
			return nil
		}
		started := e.now()
		result, err := e.connections.Jira().PollPage(ctx, rt.Config, rt.Auth, connector.PollRequest{
			Scope: r.stream.ScopeJql, WindowStart: r.start, WindowEnd: r.end, Fields: requested,
			PageToken: token, PageSize: e.opts.PageSize, TimeZone: rt.TimeZone,
		})
		r.requests++
		e.connections.Observe(ctx, rt.ID, usage.Polling, started, err)
		if err != nil {
			return err
		}
		r.resources = append(r.resources, result.Resources...)
		if result.NextPageToken == "" {
			return nil
		}
		token = result.NextPageToken
	}
}

func (e *Engine) commit(ctx context.Context, client *river.Client[pgx.Tx], r *run, lease pgtype.UUID, checkpoint time.Time) error {
	next := r.end
	if r.truncated && len(r.resources) > 0 {
		// Results are ordered by update time; continue after the last one read.
		if last := r.resources[len(r.resources)-1].UpdatedAt; last.After(checkpoint) {
			next = last
		} else {
			next = checkpoint
		}
	}
	normalizer := jira.Normalizer{Tenant: r.rt.Tenant}
	inserted := 0
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if _, err := q.LockLeasedStream(ctx, dbsql.LockLeasedStreamParams{ID: r.stream.ID, LeaseToken: lease}); err != nil {
			return fmt.Errorf("lease lost: %w", err)
		}
		ids := make([]string, 0, len(r.resources))
		for _, resource := range r.resources {
			ids = append(ids, resource.ID)
		}
		rows, err := q.GetSnapshots(ctx, dbsql.GetSnapshotsParams{StreamID: r.stream.ID, ResourceIds: ids})
		if err != nil {
			return err
		}
		previous := make(map[string]*connector.Resource, len(rows))
		for _, row := range rows {
			fields := map[string]json.RawMessage{}
			if err := json.Unmarshal(row.Fields, &fields); err != nil {
				return err
			}
			previous[row.ResourceID] = &connector.Resource{ID: row.ResourceID, Key: row.ResourceKey, UpdatedAt: row.UpdatedAt.Time, Fields: fields}
		}
		subscriptions, err := q.StreamSubscriptions(ctx, r.stream.ID)
		if err != nil {
			return err
		}
		for i := range r.resources {
			current := &r.resources[i]
			for _, event := range normalizer.Normalize(previous[current.ID], current, r.stream.StartedAt.Time) {
				created, err := e.persist(ctx, client, tx, r, event, subscriptions)
				if err != nil {
					return err
				}
				if created {
					inserted++
				}
			}
			snapshot := jira.Snapshot(current.Fields)
			data, err := json.Marshal(snapshot)
			if err != nil {
				return err
			}
			if err := q.UpsertSnapshot(ctx, dbsql.UpsertSnapshotParams{
				StreamID: r.stream.ID, ResourceID: current.ID, ResourceKey: current.Key,
				UpdatedAt: timestamp(current.UpdatedAt), Fields: data,
			}); err != nil {
				return err
			}
			previous[current.ID] = &connector.Resource{ID: current.ID, Key: current.Key, UpdatedAt: current.UpdatedAt, Fields: snapshot}
		}
		delay := int32(r.stream.IntervalSeconds)
		status := "succeeded"
		if r.truncated {
			delay, status = 1, "truncated"
		}
		if r.feedback.NearLimit() {
			// Less than 20% of the hourly quota remains: spread the remaining
			// requests out instead of running into a pause (ADR 0027).
			delay = int32(min(time.Duration(r.stream.IntervalSeconds)*2*time.Second, max(e.opts.MaxBackoff, time.Duration(r.stream.IntervalSeconds)*time.Second)).Seconds())
		}
		if err := q.CompletePoll(ctx, dbsql.CompletePollParams{
			ID: r.stream.ID, LeaseToken: lease, Checkpoint: timestamp(next), DelaySeconds: delay,
			Events: int64(inserted), Requests: int64(r.requests),
		}); err != nil {
			return err
		}
		return q.InsertPollingRun(ctx, dbsql.InsertPollingRunParams{
			StreamID: r.stream.ID, StartedAt: timestamp(r.started), WindowStart: timestamp(r.start), WindowEnd: timestamp(next),
			Status: status, Issues: int32(len(r.resources)), Events: int32(inserted), Requests: int32(r.requests),
		})
	})
	return err
}

func timestamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// persist stores an event once and routes newly stored events to matching subscriptions.
func (e *Engine) persist(ctx context.Context, client *river.Client[pgx.Tx], tx pgx.Tx, r *run, event connector.Event, subscriptions []dbsql.PollingSubscription) (bool, error) {
	q := dbsql.New(tx)
	changes, err := json.Marshal(event.Changes)
	if err != nil {
		return false, err
	}
	var connectionID pgtype.UUID
	if err := connectionID.Scan(r.stream.ConnectionID); err != nil {
		return false, err
	}
	// Changes whose resulting version BrightFlow recorded after its own write are self-caused.
	origin := "external"
	if event.Type != jira.EventIssueCreated {
		own, err := q.IsOwnWrite(ctx, dbsql.IsOwnWriteParams{ConnectionID: r.stream.ConnectionID, ResourceID: event.ResourceID, ResourceUpdatedAt: timestamp(event.OccurredAt)})
		if err != nil {
			return false, err
		}
		if own {
			origin = "brightflow"
		}
	}
	row, err := q.InsertEvent(ctx, dbsql.InsertEventParams{
		WorkspaceID: r.stream.WorkspaceID, ConnectionID: connectionID, Connector: event.Connector, Source: event.Source,
		Type: event.Type, ResourceID: event.ResourceID, ResourceKey: event.ResourceKey, OccurredAt: timestamp(event.OccurredAt),
		DeduplicationKey: event.DeduplicationKey, Payload: event.Payload, Changes: changes, Origin: origin,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // Already recorded by an earlier, overlapping poll.
	}
	if err != nil {
		return false, err
	}
	event.ID = row.ID
	event.WorkspaceID = r.stream.WorkspaceID
	event.ConnectionID = r.stream.ConnectionID
	event.ReceivedAt = row.ReceivedAt.Time
	event.CorrelationID = row.CorrelationID
	return true, e.Route(ctx, client, tx, event, origin, subscriptions)
}

// Route starts one execution per matching subscription. Delivery rows make
// job registration idempotent per event and workflow and record suppressed
// deliveries: self-caused changes (unless the trigger opts in) and runs beyond
// the per-resource loop limit.
func (e *Engine) Route(ctx context.Context, client *river.Client[pgx.Tx], tx pgx.Tx, event connector.Event, origin string, subscriptions []dbsql.PollingSubscription) error {
	q := dbsql.New(tx)
	for _, sub := range subscriptions {
		if !Matches(sub, event) {
			continue
		}
		suppressed := ""
		if origin == "brightflow" && !sub.IncludeSelf {
			suppressed = "self_caused"
		} else if e.opts.LoopLimit > 0 {
			recent, err := q.RecentResourceRuns(ctx, dbsql.RecentResourceRunsParams{
				WorkflowID: sub.WorkflowID, ConnectionID: pgUUID(event.ConnectionID), ResourceID: event.ResourceID,
				WindowSeconds: int32(e.opts.LoopWindow.Seconds()),
			})
			if err != nil {
				return err
			}
			if int(recent) >= e.opts.LoopLimit {
				suppressed = "loop_limit"
				slog.Warn("Loop limit reached; event not delivered", "workflow", sub.WorkflowID, "resource", event.ResourceKey)
			}
		}
		var execution pgtype.UUID
		if suppressed == "" {
			input, err := envelope(event)
			if err != nil {
				return err
			}
			executionID, err := workflow.EnqueueEventTx(ctx, tx, client, workflow.EventExecution{
				Workspace: sub.WorkspaceID, WorkflowID: sub.WorkflowID, Version: sub.Version,
				RequestedBy: sub.ActivatedBy, EventID: event.ID, Input: input, Limits: e.opts.Limits,
			})
			var exceeded quota.Exceeded
			switch {
			case errors.As(err, &exceeded):
				suppressed = "execution_limit"
				slog.Warn("Monthly execution limit reached; event not delivered", "workspace", sub.WorkspaceID, "workflow", sub.WorkflowID)
			case err != nil:
				return err
			default:
				execution = pgUUID(executionID)
			}
		}
		delivered, err := q.InsertEventDelivery(ctx, dbsql.InsertEventDeliveryParams{EventID: event.ID, WorkflowID: sub.WorkflowID, ExecutionID: execution, Suppressed: suppressed})
		if err != nil {
			return err
		}
		if delivered == 0 {
			return errors.New("event was already delivered")
		}
	}
	return nil
}

func pgUUID(id string) pgtype.UUID {
	var value pgtype.UUID
	_ = value.Scan(id)
	return value
}

// Matches applies a subscription's event type, start time and field filters.
func Matches(sub dbsql.PollingSubscription, event connector.Event) bool {
	if !slices.Contains(sub.EventTypes, event.Type) || event.OccurredAt.Before(sub.StartsAt.Time) {
		return false
	}
	if len(sub.Fields) == 0 || event.Type == jira.EventIssueCreated {
		return true
	}
	for _, change := range event.Changes {
		if slices.Contains(sub.Fields, change.FieldID) {
			return true
		}
	}
	return false
}

// envelope encodes the event as workflow input, shrinking the payload when it
// exceeds the execution input limits.
func envelope(event connector.Event) (json.RawMessage, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	if workflow.ValidateInput(data) == nil {
		return data, nil
	}
	var issue struct {
		ID     string                     `json:"id"`
		Key    string                     `json:"key"`
		Fields map[string]json.RawMessage `json:"fields"`
	}
	_ = json.Unmarshal(event.Payload, &issue)
	reduced := map[string]any{"id": issue.ID, "key": issue.Key, "payloadTruncated": true, "fields": jira.Snapshot(issue.Fields)}
	if event.Payload, err = json.Marshal(reduced); err != nil {
		return nil, err
	}
	if data, err = json.Marshal(event); err == nil && workflow.ValidateInput(data) == nil {
		return data, nil
	}
	event.Payload = json.RawMessage(fmt.Sprintf(`{"id":%q,"key":%q,"payloadTruncated":true}`, issue.ID, issue.Key))
	event.Changes = nil
	return json.Marshal(event)
}

// fail records the error and schedules the next attempt with exponential backoff and jitter.
func (e *Engine) fail(ctx context.Context, r *run, lease pgtype.UUID, cause error) error {
	failures := r.stream.ConsecutiveFailures + 1
	backoff := time.Duration(r.stream.IntervalSeconds) * time.Second << min(failures, 6)
	backoff = min(backoff, e.opts.MaxBackoff)
	backoff = backoff/2 + rand.N(backoff/2+1)
	var classified connector.ClassifiedError
	code := "poll_failed"
	if errors.As(cause, &classified) {
		code = string(classified.Class())
		if wait := classified.RetryAfter(); wait > backoff {
			backoff = wait
		}
	} else {
		var input jira.ErrInput
		if errors.As(cause, &input) {
			code = string(input)
		}
	}
	slog.Warn("Polling failed", "stream", r.stream.ID, "error_class", code)
	q := dbsql.New(e.pool)
	ctx = context.WithoutCancel(ctx)
	if err := q.FailPoll(ctx, dbsql.FailPollParams{
		ID: r.stream.ID, LeaseToken: lease, LastError: code, DelaySeconds: int32(max(backoff.Seconds(), 1)), Requests: int64(r.requests),
	}); err != nil {
		return err
	}
	return q.InsertPollingRun(ctx, dbsql.InsertPollingRunParams{
		StreamID: r.stream.ID, StartedAt: timestamp(r.started), WindowStart: timestamp(r.start), WindowEnd: timestamp(r.end),
		Status: "failed", Requests: int32(r.requests), Error: code,
	})
}

// RunDue leases due streams and polls them synchronously. Tests and the
// administrative "test polling" path use it; production uses Dispatch.
func (e *Engine) RunDue(ctx context.Context, client *river.Client[pgx.Tx]) (int, error) {
	var claimed []dbsql.ClaimDueStreamsRow
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		var err error
		claimed, err = dbsql.New(tx).ClaimDueStreams(ctx, dbsql.ClaimDueStreamsParams{LeaseSeconds: int32(e.opts.Lease.Seconds()), MaxStreams: 50})
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, stream := range claimed {
		if err := e.Poll(ctx, client, PollArgs{StreamID: stream.ID, Lease: uuidString(stream.LeaseToken)}); err != nil {
			return 0, err
		}
	}
	return len(claimed), nil
}
