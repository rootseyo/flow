package queue

import (
	"context"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/approvals"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/notify"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/privacy"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// A worker that disappears without releasing its job is rescued after this
// period. Workflow steps are checkpointed, so the rescued attempt resumes at
// the first node without a stored result.
const rescueAfter = 5 * time.Minute

type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "session.cleanup" }

type cleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	pool *pgxpool.Pool
}

func (w *cleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	q := dbsql.New(w.pool)
	if err := q.CleanExpiredSessions(ctx); err != nil {
		return err
	}
	// AI agent call history is kept for 90 days (ADR 0028).
	return q.DeleteOldAIAgentCalls(ctx)
}

// Config selects which queues a process works. Every client registers every
// worker so that whichever process is elected leader can schedule periodic jobs.
type Config struct {
	Workers        int
	Workflows      bool
	Polling        bool
	PollingWorkers int
	Engine         *polling.Engine
	// EventRetention is how long normalized events are kept (minimum 31 days).
	EventRetention time.Duration
	// Limits caps scheduled executions per workspace and month (ADR 0017).
	Limits quota.Limits
	// Notifier emails Administrators about failed executions (ADR 0024); nil
	// when the installation cannot send email.
	Notifier *notify.Notifier
	// ApprovalMail tells approvers about requests (ADR 0029); without a mailer
	// the requests appear only on the Approvals page.
	ApprovalMail approvals.MailWorker
	// Privacy reports stored Atlassian accounts and erases personal data on
	// request (ADR 0033); nil without BrightFlow's Atlassian app.
	Privacy *privacy.Reporter
	// RetryPolicy overrides River's exponential backoff (tests use a short fixed delay).
	RetryPolicy river.ClientRetryPolicy
}

// New returns a client that works the configured queues.
func New(pool *pgxpool.Pool, cfg Config) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &cleanupWorker{pool: pool})
	river.AddWorker(workers, &workflow.Worker{Pool: pool})
	river.AddWorker(workers, &schedule.DispatchWorker{Engine: schedule.New(pool, cfg.Limits)})
	river.AddWorker(workers, &schedule.RetentionWorker{Pool: pool, Events: cfg.EventRetention})
	periodic := []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) { return CleanupArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(15*time.Second), func() (river.JobArgs, *river.InsertOpts) { return schedule.DispatchArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) { return schedule.RetentionArgs{}, nil }, nil),
	}
	river.AddWorker(workers, &notify.Worker{Notifier: cfg.Notifier})
	river.AddWorker(workers, &approvals.MailWorker{Pool: pool, Mailer: cfg.ApprovalMail.Mailer, PublicURL: cfg.ApprovalMail.PublicURL})
	if cfg.Notifier != nil {
		periodic = append(periodic, river.NewPeriodicJob(river.PeriodicInterval(notify.Interval),
			func() (river.JobArgs, *river.InsertOpts) { return notify.Args{}, nil }, nil))
	}
	river.AddWorker(workers, &privacy.Worker{Reporter: cfg.Privacy})
	if cfg.Privacy != nil {
		periodic = append(periodic, river.NewPeriodicJob(river.PeriodicInterval(privacy.Interval),
			func() (river.JobArgs, *river.InsertOpts) { return privacy.Args{}, nil }, &river.PeriodicJobOpts{RunOnStart: true}))
	}
	if cfg.Engine != nil {
		river.AddWorker(workers, &polling.DispatchWorker{Engine: cfg.Engine})
		river.AddWorker(workers, &polling.PollWorker{Engine: cfg.Engine})
		periodic = append(periodic, river.NewPeriodicJob(river.PeriodicInterval(10*time.Second),
			func() (river.JobArgs, *river.InsertOpts) { return polling.DispatchArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true}))
	}
	queues := map[string]river.QueueConfig{}
	if cfg.Workflows {
		queues[river.QueueDefault] = river.QueueConfig{MaxWorkers: max(cfg.Workers, 1)}
	}
	if cfg.Polling && cfg.Engine != nil {
		queues[polling.Queue] = river.QueueConfig{MaxWorkers: max(cfg.PollingWorkers, 1)}
	}
	return river.NewClient(riverpgxv5.New(pool), &river.Config{
		Workers: workers, Queues: queues, PeriodicJobs: periodic, JobTimeout: time.Minute, RescueStuckJobsAfter: rescueAfter,
		RetryPolicy: cfg.RetryPolicy,
	})
}

// Inserter returns a client for HTTP-only processes. It enqueues and inspects
// jobs and leaves their execution to a worker process.
func Inserter(pool *pgxpool.Pool) (*river.Client[pgx.Tx], error) {
	return river.NewClient(riverpgxv5.New(pool), &river.Config{})
}
