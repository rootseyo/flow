// Package notify emails workspace Administrators about failed workflow
// executions (ADR 0024). A periodic job collects failures finished since the
// workspace's cursor into one digest per workspace, so a burst of failures
// produces one email per run of the job rather than one per execution.
package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

const (
	// Interval is how often the digest job runs.
	Interval = 5 * time.Minute
	// DefaultSettle leaves time for transactions that stamped finished_at
	// before committing, so a failure is never skipped by a cursor that passed it.
	DefaultSettle = time.Minute
	// scanWindow is how far back a workspace without a settings row is read.
	scanWindow = time.Hour
	// maxListed failures are named in one email; the rest are counted.
	maxListed = 10
)

// Mailer sends one plain-text email. accounts.Mailer satisfies it.
type Mailer interface {
	Send(ctx context.Context, to, subject, body string) error
}

type Notifier struct {
	Pool      *pgxpool.Pool
	Mailer    Mailer
	PublicURL string
	// Settle overrides DefaultSettle; tests shorten it.
	Settle time.Duration
}

// Run sends the due digests and returns how many emails were delivered. An
// error in one workspace does not stop the others; that workspace's cursor
// stays put so the next run retries it.
func (n *Notifier) Run(ctx context.Context) (int, error) {
	settle := n.Settle
	if settle <= 0 {
		settle = DefaultSettle
	}
	cutoff := time.Now().Add(-settle)
	ids, err := dbsql.New(n.Pool).WorkspacesWithNewFailures(ctx, dbsql.WorkspacesWithNewFailuresParams{
		Cutoff: ts(cutoff), ScanWindow: pgtype.Interval{Microseconds: scanWindow.Microseconds(), Valid: true},
	})
	if err != nil {
		slog.Error("Failure notification scan failed", "error", err)
		return 0, err
	}
	sent := 0
	var failures error
	for _, id := range ids {
		count, err := n.workspace(ctx, id, cutoff)
		sent += count
		if err != nil {
			slog.Error("Failure notification failed", "workspace", id, "error", err)
			failures = errors.Join(failures, err)
		}
	}
	return sent, failures
}

func (n *Notifier) workspace(ctx context.Context, id string, cutoff time.Time) (int, error) {
	sent := 0
	err := pgx.BeginFunc(ctx, n.Pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.EnsureWorkspaceNotifications(ctx, dbsql.EnsureWorkspaceNotificationsParams{
			WorkspaceID: id, Since: ts(cutoff.Add(-scanWindow)),
		}); err != nil {
			return err
		}
		settings, err := q.LockWorkspaceNotifications(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // another process is sending this digest
		}
		if err != nil {
			return err
		}
		advance := func(delivered bool) error {
			return q.AdvanceFailureCursor(ctx, dbsql.AdvanceFailureCursorParams{WorkspaceID: id, Cutoff: ts(cutoff), Sent: delivered})
		}
		if !settings.FailureEmail || !settings.FailuresReportedUntil.Time.Before(cutoff) {
			return advance(false)
		}
		rows, err := q.NewFailures(ctx, dbsql.NewFailuresParams{
			WorkspaceID: id, After: settings.FailuresReportedUntil, Cutoff: ts(cutoff), MaxRows: maxListed,
		})
		if err != nil {
			return err
		}
		recipients, err := q.FailureRecipients(ctx, id)
		if err != nil {
			return err
		}
		if len(rows) == 0 || len(recipients) == 0 {
			return advance(false)
		}
		subject, body := Digest(n.PublicURL, settings.WorkspaceName, location(settings.Timezone), rows)
		var lastErr error
		for _, to := range recipients {
			if err := n.Mailer.Send(ctx, to, subject, body); err != nil {
				lastErr = err
				continue
			}
			sent++
		}
		if sent == 0 {
			// Keep the cursor so the next run tries again.
			return fmt.Errorf("no recipient reached: %w", lastErr)
		}
		return advance(true)
	})
	return sent, err
}

// Digest renders the bilingual email for failures, newest first.
func Digest(publicURL, workspace string, loc *time.Location, rows []dbsql.NewFailuresRow) (string, string) {
	total := 0
	if len(rows) > 0 {
		total = int(rows[0].Total)
	}
	workspace = oneLine(workspace)
	subject := fmt.Sprintf("BrightFlow: 실행 %d건 실패 / %d failed runs in %s", total, total, workspace)
	if total == 1 {
		subject = fmt.Sprintf("BrightFlow: 실행 1건 실패 / 1 failed run in %s", workspace)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s 워크스페이스에서 실행 %d건이 실패했습니다.\n%d run(s) failed in the %s workspace.\n\n", workspace, total, total, workspace)
	for _, row := range rows {
		code := row.ErrorCode
		if code == "" {
			code = "failed"
		}
		fmt.Fprintf(&b, "- %s · %s · %s\n  %s/executions/%s\n",
			oneLine(row.WorkflowName), row.FinishedAt.Time.In(loc).Format("2006-01-02 15:04 MST"), oneLine(code), publicURL, row.ID)
	}
	if more := total - len(rows); more > 0 {
		fmt.Fprintf(&b, "\n외 %d건 / and %d more: %s/executions\n", more, more, publicURL)
	}
	fmt.Fprintf(&b, "\n관리자에게 보내는 알림입니다. 끄려면 / Administrators receive these alerts. To turn them off: %s/members\n", publicURL)
	return subject, b.String()
}

func oneLine(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func location(name string) *time.Location {
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	return time.UTC
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

type Args struct{}

func (Args) Kind() string { return "notify.failures" }

// Worker runs the Notifier as a periodic River job.
type Worker struct {
	river.WorkerDefaults[Args]
	Notifier *Notifier
}

// Work never asks River to retry: workspaces that failed keep their cursor and
// are retried by the next periodic run, so a mail outage does not pile up jobs.
func (w *Worker) Work(ctx context.Context, _ *river.Job[Args]) error {
	if w.Notifier == nil {
		return nil
	}
	if _, err := w.Notifier.Run(ctx); err != nil && ctx.Err() == nil {
		slog.Error("Failure notifications incomplete")
	}
	return nil
}

// Timeout allows for several slow mail servers in one run.
func (w *Worker) Timeout(*river.Job[Args]) time.Duration { return 4 * time.Minute }
