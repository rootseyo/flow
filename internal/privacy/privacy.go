// Package privacy reports the Atlassian accounts whose personal data
// BrightFlow stores and erases that data when Atlassian asks for it (ADR 0033).
package privacy

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

const (
	// Interval between passes. Each account is reported once per cycle period;
	// a pass only sends accounts that are due. It counts from the start of the
	// process and is not a round number: Atlassian asks apps not to report at
	// fixed times such as the top of the hour.
	Interval = 173 * time.Minute
	// DefaultCycle applies while Atlassian returns no Cycle-Period header.
	DefaultCycle = 7 * 24 * time.Hour

	active  = "active"
	updated = "updated"
	closed  = "closed"
)

// Args is the periodic job.
type Args struct{}

func (Args) Kind() string { return "privacy.report" }

// InsertOpts keeps a single job: a pass that waits for Retry-After must not be
// overtaken by the next periodic one.
func (Args) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type Worker struct {
	river.WorkerDefaults[Args]
	Reporter *Reporter
}

func (w *Worker) Timeout(*river.Job[Args]) time.Duration { return 4 * time.Minute }

func (w *Worker) Work(ctx context.Context, _ *river.Job[Args]) error {
	if w.Reporter == nil {
		return nil
	}
	err := w.Reporter.Run(ctx)
	var refused *connection.ReportError
	if errors.As(err, &refused) && refused.Status == http.StatusTooManyRequests {
		wait := min(max(refused.RetryAfter, time.Second), 24*time.Hour)
		if refused.RetryAfter == 0 {
			wait = time.Minute
		}
		slog.Warn("Personal data report is rate limited", "wait", wait.String())
		return river.JobSnooze(wait)
	}
	return err
}

// API sends one report to Atlassian.
type API interface {
	ReportAccounts(ctx context.Context, accounts []connection.ReportedAccount) (connection.ReportAnswer, error)
}

type Reporter struct {
	Pool *pgxpool.Pool
	API  API
}

func hash(id string) []byte {
	sum := sha256.Sum256([]byte(id))
	return sum[:]
}

func timestamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// Run makes one pass: it lists the stored accounts, reports those that are due
// and erases what Atlassian asked for, now or in an earlier pass. Progress is
// saved after every request, so an interrupted pass continues where it stopped.
func (r *Reporter) Run(ctx context.Context) error {
	q := dbsql.New(r.Pool)
	stored, err := collect(ctx, r.Pool)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(stored))
	hashes := make([][]byte, 0, len(stored))
	for id := range stored {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		hashes = append(hashes, hash(id))
	}
	rows, err := q.AccountReports(ctx, hashes)
	if err != nil {
		return err
	}
	known := make(map[string]dbsql.AtlassianAccountReport, len(rows))
	for _, row := range rows {
		known[string(row.AccountHash)] = row
	}
	now := time.Now()
	pending := cutoffs{}
	var due []connection.ReportedAccount
	for i, id := range ids {
		row, ok := known[string(hashes[i])]
		if ok && row.State == closed {
			pending[id] = now
			continue
		}
		if ok && row.State == updated && !stored[id].After(row.ReportedAt.Time) {
			// Left from an interrupted pass or a run that had not finished.
			pending[id] = row.ReportedAt.Time
		}
		if !ok || !row.NextReportAt.Time.After(now) {
			due = append(due, connection.ReportedAccount{AccountID: id, UpdatedAt: stored[id].UTC()})
		}
	}
	// Erase first: a failing report must not delay an erasure.
	if err := erase(ctx, r.Pool, pending); err != nil {
		return err
	}
	var failed error
	for batch := range slices.Chunk(due, connection.MaxReportedAccounts) {
		if failed = r.report(ctx, batch); failed != nil {
			break
		}
	}
	if errors.Is(failed, connection.ErrNoReportingConnection) {
		slog.Warn("Stored Atlassian accounts cannot be reported: no Jira Cloud connection is authorized through BrightFlow's app", "accounts", len(due))
		return nil
	}
	if failed != nil {
		return failed
	}
	if len(due)+len(pending) > 0 {
		slog.Info("Atlassian personal data pass finished", "reported", len(due), "erased_earlier", len(pending))
	}
	return q.ForgetAccountReports(ctx)
}

func (r *Reporter) report(ctx context.Context, batch []connection.ReportedAccount) error {
	// Data read while the request is under way is newer than the report.
	reportedAt := time.Now()
	answer, err := r.API.ReportAccounts(ctx, batch)
	var refused *connection.ReportError
	if errors.As(err, &refused) && refused.Status == http.StatusBadRequest && len(batch) > 1 {
		// One malformed account must not keep the others from being reported.
		half := len(batch) / 2
		if err := r.report(ctx, batch[:half]); err != nil && !badRequest(err) {
			return err
		}
		return r.report(ctx, batch[half:])
	}
	if err != nil && !badRequest(err) {
		return err
	}
	if err != nil {
		slog.Error("Atlassian rejected a personal data report", "error_type", refused.Type)
	}
	hashes, states := make([][]byte, len(batch)), make([]string, len(batch))
	requested := cutoffs{}
	for i, account := range batch {
		hashes[i], states[i] = hash(account.AccountID), active
		switch status := answer.Statuses[account.AccountID]; status {
		case closed:
			states[i], requested[account.AccountID] = closed, time.Now()
		case updated:
			states[i], requested[account.AccountID] = updated, reportedAt
		case "":
		default:
			slog.Error("Atlassian returned an unknown personal data status")
		}
	}
	// Saved before erasing: if the erasure is interrupted, the next pass
	// repeats it without another report.
	if err := dbsql.New(r.Pool).SaveAccountReports(ctx, dbsql.SaveAccountReportsParams{
		Hashes: hashes, States: states, ReportedAt: timestamp(reportedAt), NextReportAt: timestamp(reportedAt.Add(cycle(answer.CyclePeriod))),
	}); err != nil {
		return err
	}
	if len(requested) > 0 {
		slog.Info("Atlassian requested erasure of personal data", "accounts", len(requested))
	}
	return erase(ctx, r.Pool, requested)
}

func badRequest(err error) bool {
	var refused *connection.ReportError
	return errors.As(err, &refused) && refused.Status == http.StatusBadRequest
}

// cycle reads the Cycle-Period header. Atlassian documents the header but not
// its unit; the default is given in days, so a small number is read as days
// and one of at least an hour as seconds, like Retry-After. Anything else
// keeps the default.
func cycle(header string) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return DefaultCycle
	}
	n, err := strconv.Atoi(header)
	switch {
	case err == nil && n >= 1 && n <= 90:
		return time.Duration(n) * 24 * time.Hour
	case err == nil && n >= 3600 && n <= 90*24*3600:
		return time.Duration(n) * time.Second
	}
	slog.Warn("Unreadable Cycle-Period header; keeping 7 days")
	return DefaultCycle
}
