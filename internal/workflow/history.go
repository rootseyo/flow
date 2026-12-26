package workflow

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5/pgtype"
)

// ErrInvalidHistoryFilter reports an unknown status or a malformed cursor.
var ErrInvalidHistoryFilter = errors.New("invalid execution filter")

// ExecutionSummary is one row of the workspace execution history.
type ExecutionSummary struct {
	ID           string `json:"id"`
	WorkflowID   string `json:"workflowId"`
	WorkflowName string `json:"workflowName"`
	Version      int32  `json:"version"`
	Status       string `json:"status"`
	// WaitingFor is "approval" while a running execution waits for a person.
	WaitingFor string     `json:"waitingFor,omitempty"`
	ErrorCode  string     `json:"errorCode,omitempty"`
	FailedNode string     `json:"failedNode,omitempty"`
	Trigger    Trigger    `json:"trigger"`
	CreatedAt  time.Time  `json:"createdAt"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// Trigger says what started an execution. Kind is "manual" or "event"; event
// details are empty once retention has removed the event.
type Trigger struct {
	Kind      string `json:"kind"`
	Connector string `json:"connector,omitempty"`
	Type      string `json:"type,omitempty"`
	Resource  string `json:"resource,omitempty"`
}

type HistoryFilter struct {
	Status     string
	WorkflowID string
	Cursor     string
}

type ExecutionHistory struct {
	Items []ExecutionSummary `json:"items"`
	Next  string             `json:"next,omitempty"`
}

const historyPage = 50

// History lists executions across the workspace, newest first, 50 per page.
func (s *Service) History(ctx context.Context, workspace string, filter HistoryFilter) (ExecutionHistory, error) {
	params := dbsql.ListWorkspaceExecutionsParams{WorkspaceID: workspace}
	switch filter.Status {
	case "":
	case queued, running, succeeded, failed:
		params.Status = pgtype.Text{String: filter.Status, Valid: true}
	default:
		return ExecutionHistory{}, ErrInvalidHistoryFilter
	}
	if filter.WorkflowID != "" {
		if err := params.WorkflowID.Scan(filter.WorkflowID); err != nil {
			return ExecutionHistory{}, ErrInvalidHistoryFilter
		}
	}
	if filter.Cursor != "" {
		created, id, err := decodeCursor(filter.Cursor)
		if err != nil {
			return ExecutionHistory{}, ErrInvalidHistoryFilter
		}
		params.BeforeCreated = pgtype.Timestamptz{Time: created, Valid: true}
		if err := params.BeforeID.Scan(id); err != nil {
			return ExecutionHistory{}, ErrInvalidHistoryFilter
		}
	}
	rows, err := dbsql.New(s.pool).ListWorkspaceExecutions(ctx, params)
	if err != nil {
		return ExecutionHistory{}, err
	}
	page := ExecutionHistory{Items: make([]ExecutionSummary, 0, min(len(rows), historyPage))}
	for i, row := range rows {
		if i == historyPage {
			last := page.Items[historyPage-1]
			page.Next = encodeCursor(last.CreatedAt, last.ID)
			break
		}
		trigger := Trigger{Kind: "manual"}
		if row.TriggerKind == "event" {
			trigger = Trigger{Kind: "event", Connector: row.TriggerConnector, Type: row.TriggerType, Resource: row.TriggerResource}
		}
		page.Items = append(page.Items, ExecutionSummary{
			ID: row.ID, WorkflowID: row.WorkflowID, WorkflowName: row.WorkflowName, Version: row.Version,
			Status: row.Status, WaitingFor: waitingFor(row.WaitingApproval), ErrorCode: row.ErrorCode, FailedNode: row.FailedNode, Trigger: trigger,
			CreatedAt: row.CreatedAt.Time, StartedAt: timePointer(row.StartedAt), FinishedAt: timePointer(row.FinishedAt),
		})
	}
	return page, nil
}

func waitingFor(approval bool) string {
	if approval {
		return "approval"
	}
	return ""
}

func encodeCursor(created time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(created.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func decodeCursor(cursor string) (time.Time, string, error) {
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", err
	}
	stamp, id, ok := strings.Cut(string(data), "|")
	if !ok {
		return time.Time{}, "", ErrInvalidHistoryFilter
	}
	created, err := time.Parse(time.RFC3339Nano, stamp)
	return created, id, err
}
