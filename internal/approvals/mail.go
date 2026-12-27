package approvals

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

// Mailer sends one plain-text email. accounts.Mailer satisfies it.
type Mailer interface {
	Send(ctx context.Context, to, subject, body string) error
}

// MailArgs tells one approver about one request, so a retry after a mail
// failure never repeats an email to the others.
type MailArgs struct {
	ApprovalID string `json:"approvalId"`
	UserID     string `json:"userId"`
}

func (MailArgs) Kind() string { return "approval.mail" }

type MailWorker struct {
	river.WorkerDefaults[MailArgs]
	Pool *pgxpool.Pool
	// Mailer is nil when the installation cannot send email.
	Mailer    Mailer
	PublicURL string
}

func (w *MailWorker) Work(ctx context.Context, job *river.Job[MailArgs]) error {
	if w.Mailer == nil {
		return nil
	}
	row, err := dbsql.New(w.Pool).ApprovalMail(ctx, dbsql.ApprovalMailParams{ID: job.Args.ApprovalID, UserID: job.Args.UserID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(row.Timezone)
	if err != nil {
		loc = time.UTC
	}
	subject, body := mail(w.PublicURL, row, loc)
	return w.Mailer.Send(ctx, row.Email, subject, body)
}

// mail has no approve link: mail scanners open links. It leaves out the
// message, which may hold data that should not travel by email.
func mail(publicURL string, row dbsql.ApprovalMailRow, loc *time.Location) (string, string) {
	oneLine := func(v string) string { return strings.Join(strings.Fields(v), " ") }
	title, name, workspace := oneLine(row.Title), oneLine(row.WorkflowName), oneLine(row.WorkspaceName)
	deadline := row.ExpiresAt.Time.In(loc).Format("2006-01-02 15:04 MST")
	return "BrightFlow: 승인 요청 / Approval needed: " + title,
		fmt.Sprintf("%s\n\n워크플로 / Workflow: %s (%s)\n기한 / Decide by: %s\n\n내용을 확인하고 승인하거나 반려하세요. / Review and decide:\n%s/approvals\n",
			title, name, workspace, deadline, strings.TrimRight(publicURL, "/"))
}
