// Package system reports operational health for the administration UI:
// database, job queue, worker liveness, executions, polling, schedules and
// connections. Every check is read-only.
package system

import (
	"context"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	OK      = "ok"
	Warning = "warning"
	Error   = "error"
	Off     = "disabled"
)

// Thresholds. Overdue windows are wider than the dispatch periods (15 s for
// schedules and polling) so a single slow cycle is not reported.
var (
	BacklogWarning  = 5 * time.Minute
	StalledAfter    = time.Hour
	PollingOverdue  = 5 * time.Minute
	ScheduleOverdue = 2 * time.Minute
)

type Check struct {
	Name   string         `json:"name"`
	Status string         `json:"status"`
	Reason string         `json:"reason,omitempty"`
	Values map[string]any `json:"values"`
}

type Health struct {
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checkedAt"`
	Checks    []Check   `json:"checks"`
}

type Service struct {
	pool *pgxpool.Pool
	// Polling reports whether polling triggers can run (a credential key is configured).
	Polling bool
}

func New(pool *pgxpool.Pool, polling bool) *Service { return &Service{pool: pool, Polling: polling} }

// Health runs every check for one workspace, or for the whole instance when
// workspace is empty (operator view). A failing check is reported, not returned as an
// error, except when the database itself cannot be queried.
func (s *Service) Health(ctx context.Context, workspace string) (Health, error) {
	now := time.Now()
	report := Health{Status: OK, CheckedAt: now}
	checks := []func(context.Context, string, time.Time) (Check, error){
		s.database, s.queue, s.executions, s.polling, s.schedules, s.connections,
	}
	for _, check := range checks {
		c, err := check(ctx, workspace, now)
		if err != nil {
			return Health{}, err
		}
		report.Checks = append(report.Checks, c)
		report.Status = worst(report.Status, c.Status)
	}
	return report, nil
}

func worst(a, b string) string {
	rank := map[string]int{Off: 0, OK: 0, Warning: 1, Error: 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// database checks that the database answers. The schema version describes
// the instance's deployment and is reported only in the operator view.
func (s *Service) database(ctx context.Context, workspace string, _ time.Time) (Check, error) {
	start := time.Now()
	var version int64
	if err := s.pool.QueryRow(ctx, `SELECT coalesce(max(version_id), 0) FROM schema_migrations WHERE is_applied`).Scan(&version); err != nil {
		return Check{}, err
	}
	c := Check{Name: "database", Status: OK, Values: map[string]any{"latencyMs": time.Since(start).Milliseconds()}}
	if workspace == "" {
		c.Values["schemaVersion"] = version
	}
	return c, nil
}

// workspaceJobs selects the River jobs doing one workspace's work: workflow
// executions and polling streams. Instance jobs (schedule dispatch, retention,
// session cleanup) and other workspaces' jobs are left out.
const workspaceJobs = `SELECT j.* FROM river_job j JOIN workflow_executions e ON e.job_id = j.id WHERE e.workspace_id = $1
	UNION ALL
	SELECT j.* FROM river_job j JOIN polling_streams p ON j.kind = 'polling.stream' AND j.args->>'streamId' = p.id::text
	WHERE p.workspace_id = $1`

// queue inspects River. The operator view (empty workspace) counts every job
// on the instance. A workspace sees only the jobs running its own work, so a
// tenant learns nothing about other workspaces' load; whether workers are
// online is reported to everyone because it decides whether its work runs.
func (s *Service) queue(ctx context.Context, workspace string, now time.Time) (Check, error) {
	var available, running, retryable, scheduled, discarded int64
	var oldest pgtype.Timestamptz
	from, args := "river_job", []any{}
	if workspace != "" {
		from, args = "("+workspaceJobs+") j", []any{workspace}
	}
	if err := s.pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE state = 'available'),
		count(*) FILTER (WHERE state = 'running'),
		count(*) FILTER (WHERE state = 'retryable'),
		count(*) FILTER (WHERE state = 'scheduled'),
		count(*) FILTER (WHERE state = 'discarded' AND finalized_at > now() - interval '24 hours'),
		min(scheduled_at) FILTER (WHERE state = 'available')
		FROM `+from, args...).Scan(&available, &running, &retryable, &scheduled, &discarded, &oldest); err != nil {
		return Check{}, err
	}
	// A started worker client keeps renewing River's leadership; no live leader
	// means no worker, poller or scheduler process is running.
	var leader bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM river_leader WHERE expires_at > now())`).Scan(&leader); err != nil {
		return Check{}, err
	}
	c := Check{Name: "queue", Status: OK, Values: map[string]any{
		"workersOnline": leader, "available": available, "running": running, "retryable": retryable,
		"scheduled": scheduled, "discarded24h": discarded,
	}}
	if oldest.Valid {
		age := max(now.Sub(oldest.Time), 0)
		c.Values["oldestWaitingSeconds"] = int64(age.Seconds())
		if age > BacklogWarning {
			c.Status, c.Reason = Warning, "queue_backlog"
		}
	}
	if !leader {
		c.Status, c.Reason = Error, "workers_offline"
	}
	return c, nil
}

func (s *Service) executions(ctx context.Context, workspace string, now time.Time) (Check, error) {
	q := dbsql.New(s.pool)
	counts, err := q.ExecutionStatusCounts(ctx, dbsql.ExecutionStatusCountsParams{WorkspaceID: scope(workspace), Since: ts(now.Add(-24 * time.Hour))})
	if err != nil {
		return Check{}, err
	}
	values := map[string]any{"queued": 0, "running": 0, "succeeded": 0, "failed": 0}
	for _, row := range counts {
		values[row.Status] = row.Executions
	}
	stalled, err := q.StalledExecutions(ctx, dbsql.StalledExecutionsParams{WorkspaceID: scope(workspace), Before: ts(now.Add(-StalledAfter))})
	if err != nil {
		return Check{}, err
	}
	values["stalled"] = stalled
	c := Check{Name: "executions", Status: OK, Values: values}
	if stalled > 0 {
		c.Status, c.Reason = Warning, "executions_stalled"
	}
	return c, nil
}

func (s *Service) polling(ctx context.Context, workspace string, now time.Time) (Check, error) {
	if !s.Polling {
		return Check{Name: "polling", Status: Off, Reason: "polling_disabled", Values: map[string]any{}}, nil
	}
	row, err := dbsql.New(s.pool).PollingHealth(ctx, dbsql.PollingHealthParams{WorkspaceID: scope(workspace), OverdueBefore: ts(now.Add(-PollingOverdue))})
	if err != nil {
		return Check{}, err
	}
	c := Check{Name: "polling", Status: OK, Values: map[string]any{
		"streams": row.Streams, "active": row.Active, "paused": row.Paused, "failing": row.Failing,
		"overdue": row.Overdue, "lastSuccessAt": optional(row.LastSuccessAt),
	}}
	switch {
	case row.Overdue > 0:
		c.Status, c.Reason = Warning, "polling_overdue"
	case row.Failing > 0:
		c.Status, c.Reason = Warning, "polling_failing"
	}
	return c, nil
}

func (s *Service) schedules(ctx context.Context, workspace string, now time.Time) (Check, error) {
	row, err := dbsql.New(s.pool).ScheduleHealth(ctx, dbsql.ScheduleHealthParams{WorkspaceID: scope(workspace), OverdueBefore: ts(now.Add(-ScheduleOverdue))})
	if err != nil {
		return Check{}, err
	}
	c := Check{Name: "schedules", Status: OK, Values: map[string]any{
		"schedules": row.Schedules, "overdue": row.Overdue, "lastRunAt": optional(row.LastRunAt),
	}}
	if row.Overdue > 0 {
		c.Status, c.Reason = Warning, "schedules_overdue"
	}
	return c, nil
}

func (s *Service) connections(ctx context.Context, workspace string, now time.Time) (Check, error) {
	rows, err := dbsql.New(s.pool).ConnectionHealth(ctx, scope(workspace))
	if err != nil {
		return Check{}, err
	}
	unhealthy, limited, near := 0, 0, 0
	for _, row := range rows {
		if row.RateLimitedUntil.Valid && row.RateLimitedUntil.Time.After(now) {
			limited++
		}
		if row.NearLimitAt.Valid && now.Sub(row.NearLimitAt.Time) < time.Hour {
			near++
		}
		switch row.Status {
		case "CONNECTED", "CONFIGURATION_REQUIRED", "RATE_LIMITED":
		default:
			unhealthy++
		}
	}
	c := Check{Name: "connections", Status: OK, Values: map[string]any{
		"connections": len(rows), "unhealthy": unhealthy, "rateLimited": limited, "nearLimit": near,
	}}
	switch {
	case unhealthy > 0:
		c.Status, c.Reason = Warning, "connections_unhealthy"
	case limited > 0:
		c.Status, c.Reason = Warning, "connections_rate_limited"
	case near > 0:
		c.Status, c.Reason = Warning, "connections_near_limit"
	}
	return c, nil
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func optional(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// scope returns NULL (every workspace) for an empty workspace ID.
func scope(workspace string) pgtype.UUID {
	var id pgtype.UUID
	if workspace != "" {
		_ = id.Scan(workspace)
	}
	return id
}
