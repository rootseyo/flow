// Package schedule starts workflows on cron schedules. Each tick becomes a
// normalized event with a deterministic deduplication key, so concurrent
// dispatchers and retries start a workflow at most once per tick.
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/robfig/cron/v3"
)

const (
	TriggerType = "core.schedule"
	EventType   = "schedule.tick"
)

// MinInterval is the shortest gap allowed between two runs of a schedule.
var MinInterval = time.Minute

// Parse validates a standard five-field cron expression or descriptor
// (@hourly, @daily, @every 15m) in an IANA time zone.
func Parse(spec, zone string) (cron.Schedule, *time.Location, error) {
	if zone == "" {
		zone = "UTC"
	}
	location, err := time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		return nil, nil, errors.New("timeZone must be an IANA time zone such as Asia/Seoul")
	}
	if len(spec) > 100 {
		return nil, nil, errors.New("cron expression is too long")
	}
	schedule, err := cron.ParseStandard(spec)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid cron expression: %w", err)
	}
	first := schedule.Next(time.Now().In(location))
	if first.IsZero() {
		return nil, nil, errors.New("the schedule never runs")
	}
	for i, previous := 0, first; i < 20; i++ {
		next := schedule.Next(previous)
		if next.Sub(previous) < MinInterval {
			return nil, nil, fmt.Errorf("runs must be at least %s apart", MinInterval)
		}
		previous = next
	}
	return schedule, location, nil
}

// Next returns the first run strictly after from.
func Next(spec, zone string, from time.Time) (time.Time, error) {
	schedule, location, err := Parse(spec, zone)
	if err != nil {
		return time.Time{}, err
	}
	return schedule.Next(from.In(location)), nil
}

type Engine struct {
	pool   *pgxpool.Pool
	limits quota.Limits
}

// New returns a schedule engine; limits caps executions per workspace and month (ADR 0017).
func New(pool *pgxpool.Pool, limits quota.Limits) *Engine { return &Engine{pool: pool, limits: limits} }

// DispatchArgs is the periodic job that starts due schedules.
type DispatchArgs struct{}

func (DispatchArgs) Kind() string { return "schedule.dispatch" }
func (DispatchArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 1}
}

type DispatchWorker struct {
	river.WorkerDefaults[DispatchArgs]
	Engine *Engine
}

func (w *DispatchWorker) Work(ctx context.Context, _ *river.Job[DispatchArgs]) error {
	_, err := w.Engine.RunDue(ctx, river.ClientFromContext[pgx.Tx](ctx))
	return err
}

// RunDue starts every due schedule once. Ticks missed while BrightFlow was
// stopped are not replayed: the latest due tick runs and the schedule moves on.
func (e *Engine) RunDue(ctx context.Context, client *river.Client[pgx.Tx]) (int, error) {
	started := 0
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		due, err := q.ClaimDueSchedules(ctx, 100)
		if err != nil {
			return err
		}
		now := time.Now()
		for _, sub := range due {
			next, err := Next(sub.Cron, sub.TimeZone, now)
			if err != nil {
				// The stored schedule no longer parses (e.g. a removed time zone); retry in an hour.
				next = now.Add(time.Hour)
			}
			tick := sub.NextRunAt.Time
			if err == nil {
				created, err := e.start(ctx, client, tx, sub, tick)
				if err != nil {
					return err
				}
				if created {
					started++
				}
			}
			if err := q.AdvanceSchedule(ctx, dbsql.AdvanceScheduleParams{
				WorkflowID: sub.WorkflowID, NextRunAt: ts(next), LastRunAt: ts(now),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return started, err
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func (e *Engine) start(ctx context.Context, client *river.Client[pgx.Tx], tx pgx.Tx, sub dbsql.ScheduleSubscription, tick time.Time) (bool, error) {
	q := dbsql.New(tx)
	payload, err := json.Marshal(map[string]any{"scheduledAt": tick, "cron": sub.Cron, "timeZone": sub.TimeZone})
	if err != nil {
		return false, err
	}
	event := connector.Event{
		SchemaVersion: connector.EventSchemaVersion, WorkspaceID: sub.WorkspaceID, Connector: "schedule", Source: "schedule",
		Type: EventType, ResourceID: sub.WorkflowID, ResourceKey: sub.NodeID, OccurredAt: tick,
		DeduplicationKey: fmt.Sprintf("schedule:%s:%d", sub.WorkflowID, tick.UnixMicro()), Payload: payload, Changes: []connector.Change{},
	}
	row, err := q.InsertEvent(ctx, dbsql.InsertEventParams{
		WorkspaceID: sub.WorkspaceID, Connector: event.Connector, Source: event.Source, Type: event.Type,
		ResourceID: event.ResourceID, ResourceKey: event.ResourceKey, OccurredAt: ts(tick),
		DeduplicationKey: event.DeduplicationKey, Payload: payload, Changes: []byte("[]"), Origin: "external",
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // This tick already ran.
	}
	if err != nil {
		return false, err
	}
	event.ID, event.ReceivedAt, event.CorrelationID = row.ID, row.ReceivedAt.Time, row.CorrelationID
	input, err := json.Marshal(event)
	if err != nil {
		return false, err
	}
	executionID, err := workflow.EnqueueEventTx(ctx, tx, client, workflow.EventExecution{
		Workspace: sub.WorkspaceID, WorkflowID: sub.WorkflowID, Version: sub.Version,
		RequestedBy: sub.ActivatedBy, EventID: event.ID, Input: input, Limits: e.limits,
	})
	if errors.As(err, new(quota.Exceeded)) {
		// The tick is recorded as suppressed so that it is not retried.
		slog.Warn("Monthly execution limit reached; schedule tick skipped", "workspace", sub.WorkspaceID, "workflow", sub.WorkflowID)
		_, err = q.InsertEventDelivery(ctx, dbsql.InsertEventDeliveryParams{EventID: event.ID, WorkflowID: sub.WorkflowID, Suppressed: "execution_limit"})
		return false, err
	}
	if err != nil {
		return false, err
	}
	var execution pgtype.UUID
	if err := execution.Scan(executionID); err != nil {
		return false, err
	}
	_, err = q.InsertEventDelivery(ctx, dbsql.InsertEventDeliveryParams{EventID: event.ID, WorkflowID: sub.WorkflowID, ExecutionID: execution})
	return err == nil, err
}

// RetentionArgs is the daily cleanup of operational history.
type RetentionArgs struct{}

func (RetentionArgs) Kind() string { return "maintenance.retention" }

type RetentionWorker struct {
	river.WorkerDefaults[RetentionArgs]
	Pool *pgxpool.Pool
	// Events is how long normalized events (and their deduplication keys) are kept.
	Events time.Duration
}

// MinEventRetention keeps deduplication keys longer than the furthest checkpoint reset (30 days).
const MinEventRetention = 31 * 24 * time.Hour

func (w *RetentionWorker) Work(ctx context.Context, _ *river.Job[RetentionArgs]) error {
	q := dbsql.New(w.Pool)
	before := time.Now().Add(-max(w.Events, MinEventRetention))
	for {
		deleted, err := q.DeleteOldEvents(ctx, ts(before))
		if err != nil {
			return err
		}
		if deleted < 10000 {
			break
		}
	}
	if _, err := q.DeleteOldConnectorWrites(ctx, ts(before)); err != nil {
		return err
	}
	if _, err := q.DeleteOldPollingRuns(ctx, ts(time.Now().Add(-30*24*time.Hour))); err != nil {
		return err
	}
	_, err := q.DeleteOldMetrics(ctx, ts(time.Now().Add(-400*24*time.Hour)))
	return err
}
