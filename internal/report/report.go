// Package report writes the approval and execution report for auditors
// (ADR 0031): who started a run, who decided, what ran and how it ended.
package report

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxDays is the longest period of one report.
const MaxDays = 366

var ErrPeriod = errors.New("invalid_report_period")

// Period is a range of whole days in a time zone, both ends included.
type Period struct {
	From, To     string
	since, until time.Time
	zone         *time.Location
}

// ParsePeriod reads two dates (YYYY-MM-DD) in the workspace's time zone.
func ParsePeriod(from, to, zone string) (Period, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	since, err := time.ParseInLocation(time.DateOnly, from, loc)
	if err != nil {
		return Period{}, ErrPeriod
	}
	last, err := time.ParseInLocation(time.DateOnly, to, loc)
	if err != nil || last.Before(since) || since.Year() < 2000 || !last.Before(since.AddDate(0, 0, MaxDays)) {
		return Period{}, ErrPeriod
	}
	return Period{From: from, To: to, since: since, until: last.AddDate(0, 0, 1), zone: loc}, nil
}

var headers = map[string][]string{
	"en": {"Run started", "Workflow", "Version", "Started by", "Run status", "Step", "Step type", "Request or task", "Request details", "Agent",
		"Step requested", "Result", "Decided by", "Decided or finished", "Comment", "Error code", "Exit code", "Run ID"},
	"ko": {"실행 시작", "워크플로", "버전", "시작한 사람 또는 이벤트", "실행 상태", "단계", "단계 종류", "요청 또는 작업", "요청 내용", "에이전트",
		"단계 요청 시각", "결과", "결정한 사람", "결정 또는 완료 시각", "의견", "오류 코드", "종료 코드", "실행 ID"},
}

var labels = map[string]map[string]string{
	"en": {
		"queued": "Queued", "running": "Running", "succeeded": "Succeeded", "failed": "Failed", "skipped": "Skipped",
		"open": "Waiting for a decision", "undecided": "Run ended without a decision", "approved": "Approved", "rejected": "Rejected", "expired": "Expired",
		"interrupted": "Interrupted", "deleted": "Deleted account", "event": "Event (removed by retention)",
		"core.approval": "Approval", "agent.run": "Agent task",
	},
	"ko": {
		"queued": "대기 중", "running": "실행 중", "succeeded": "성공", "failed": "실패", "skipped": "건너뜀",
		"open": "승인 대기 중", "undecided": "결정 없이 실행 종료", "approved": "승인", "rejected": "반려", "expired": "기한 만료",
		"interrupted": "중단됨", "deleted": "삭제된 계정", "event": "이벤트(보존 기간 만료로 삭제됨)",
		"core.approval": "승인", "agent.run": "에이전트 작업",
	},
}

// Language returns a supported language, English by default.
func Language(lang string) string {
	if _, ok := headers[lang]; ok {
		return lang
	}
	return "en"
}

type Service struct {
	pool *pgxpool.Pool
	// Batch is the number of rows read at once.
	Batch int32
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool, Batch: 1000} }

// Audit records that a person took the data out of BrightFlow.
func (s *Service) Audit(ctx context.Context, actor auth.Identity, period Period) error {
	detail, err := json.Marshal(map[string]string{"from": period.From, "to": period.To})
	if err != nil {
		return err
	}
	return dbsql.New(s.pool).AuditMember(ctx, dbsql.AuditMemberParams{
		WorkspaceID: actor.WorkspaceID, ActorID: auth.UUID(actor.UserID), Action: "report.exported", Detail: detail,
	})
}

// Write streams the report as CSV. All rows come from one snapshot. A failure
// after the first bytes returns an error, and the caller must break the
// connection so that a cut report never looks complete.
func (s *Service) Write(ctx context.Context, w io.Writer, workspace string, period Period, lang string) error {
	lang = Language(lang)
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		next := dbsql.ReportStepsParams{
			WorkspaceID: workspace, Since: timestamp(period.since), Until: timestamp(period.until), MaxRows: s.Batch,
			AfterCreated: timestamp(period.since), AfterID: "00000000-0000-0000-0000-000000000000", AfterPosition: -1,
		}
		var out *csv.Writer
		for {
			rows, err := q.ReportSteps(ctx, next)
			if err != nil {
				return err
			}
			if out == nil {
				// The byte order mark makes Excel read Korean text as UTF-8.
				if _, err := io.WriteString(w, "\ufeff"); err != nil {
					return err
				}
				out = csv.NewWriter(w)
				out.UseCRLF = true
				if err := out.Write(headers[lang]); err != nil {
					return err
				}
			}
			for _, row := range rows {
				if err := out.Write(record(row, period.zone, labels[lang])); err != nil {
					return err
				}
			}
			if out.Flush(); out.Error() != nil {
				return out.Error()
			}
			if len(rows) < int(s.Batch) {
				return nil
			}
			last := rows[len(rows)-1]
			next.AfterCreated, next.AfterID, next.AfterPosition = last.StartedAt, last.ExecutionID, last.Position
		}
	})
}

func timestamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func record(row dbsql.ReportStepsRow, zone *time.Location, label map[string]string) []string {
	// The offset keeps times unambiguous when a report leaves its time zone.
	when := func(t pgtype.Timestamptz) string {
		if !t.Valid {
			return ""
		}
		return t.Time.In(zone).Format("2006-01-02 15:04:05 -07:00")
	}
	starter := row.Requester
	switch {
	case row.TriggerKind != "manual":
		// requested_by is then the person who activated the trigger.
		starter = strings.TrimSuffix(row.TriggerConnector+" "+row.TriggerResource, " ")
		if row.TriggerConnector == "" {
			starter = label["event"]
		}
	case row.RequesterDeleted:
		starter = label["deleted"]
	}
	decider := row.Decider
	if row.DeciderDeleted {
		decider = label["deleted"]
	}
	ended := row.RunStatus == "succeeded" || row.RunStatus == "failed"
	result, finished := row.StepStatus, row.FinishedAt
	switch {
	case row.ApprovalState == "open" && ended:
		result = "undecided"
	case row.ApprovalState != "":
		result = row.ApprovalState
		if row.DecidedAt.Valid {
			finished = row.DecidedAt
		}
	case result == "" && ended:
		result = "interrupted"
	case result == "":
		result = "running"
	}
	typ := row.NodeType
	if name := label[typ]; name != "" {
		typ = name
	}
	subject := row.Title
	target := ""
	if row.NodeType == "agent.run" {
		subject, target = row.Task, row.Target
	}
	cells := []string{
		when(row.StartedAt), row.WorkflowName, strconv.Itoa(int(row.Version)), starter, label[row.RunStatus], row.NodeID, typ, subject, row.Message, target,
		when(row.RequestedAt), label[result], decider, when(finished), row.Comment, row.ErrorCode, row.ExitCode, row.ExecutionID,
	}
	for i, cell := range cells {
		// Agents report failures to run a task as negative exit codes.
		if i != 16 {
			cells[i] = safe(cell)
		}
	}
	return cells
}

// safe keeps spreadsheets from running text written by others as a formula.
func safe(cell string) string {
	if trimmed := strings.TrimLeft(cell, " \t\r\n"); trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + cell
	}
	return cell
}
