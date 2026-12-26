// Package approvals lets a workflow wait for a person's decision (ADR 0029).
// The master enforces the decision; it is separate from the passkey approval
// of agent commands in internal/agent/approval.
package approvals

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

const (
	Approved = "approved"
	Rejected = "rejected"

	open    = "open"
	expired = "expired"

	MaxTitle   = 200
	MaxMessage = 10_000
	MaxComment = 2_000
	// MaxTimeoutHours is 30 days.
	MaxTimeoutHours     = 720
	DefaultTimeoutHours = 72

	// DefaultRecheck bounds how long a decision can go unnoticed when River
	// could not wake the job because it was running at that moment.
	DefaultRecheck = time.Minute
)

var (
	ErrNotFound        = errors.New("approval_not_found")
	ErrClosed          = errors.New("approval_closed")
	ErrNotApprover     = errors.New("approval_not_approver")
	ErrOwnRequest      = errors.New("approval_own_request")
	ErrCommentRequired = errors.New("approval_comment_required")
	ErrInvalid         = errors.New("invalid_approval_decision")
)

type Service struct {
	pool   *pgxpool.Pool
	client *river.Client[pgx.Tx]
	// Recheck overrides DefaultRecheck; tests shorten it.
	Recheck time.Duration
}

// New returns the service. The client enqueues emails and wakes waiting jobs.
func New(pool *pgxpool.Pool, client *river.Client[pgx.Tx]) *Service {
	return &Service{pool: pool, client: client, Recheck: DefaultRecheck}
}

// Request is what a workflow step asks for. No approvers means every Administrator.
type Request struct {
	Workspace, ExecutionID, NodeID string
	Title, Message                 string
	Approvers                      []string
	AllowRequester                 bool
	TimeoutHours                   int
}

func permanent(code string) error { return &workflow.ActionError{Code: code, Permanent: true} }

// Ask stores the request and queues one email per approver. Asking again for
// the same step keeps the first request.
func (s *Service) Ask(ctx context.Context, in Request) error {
	// PostgreSQL text cannot hold NUL.
	in.Title = strings.Join(strings.Fields(strings.ReplaceAll(in.Title, "\x00", "")), " ")
	in.Message = strings.TrimSpace(strings.ReplaceAll(in.Message, "\x00", ""))
	// A shortened request could hide what is being approved, so it is refused.
	if utf8.RuneCountInString(in.Title) > MaxTitle || utf8.RuneCountInString(in.Message) > MaxMessage {
		return permanent("approval_text_too_long")
	}
	if in.Title == "" {
		return permanent("approval_title_empty")
	}
	if in.Approvers == nil {
		in.Approvers = []string{}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		excluded := ""
		if !in.AllowRequester {
			var err error
			if excluded, err = q.ApprovalRequester(ctx, dbsql.ApprovalRequesterParams{ID: in.ExecutionID, WorkspaceID: in.Workspace}); err != nil {
				return err
			}
		}
		people, err := q.EligibleApprovers(ctx, dbsql.EligibleApproversParams{WorkspaceID: in.Workspace, ApproverIds: in.Approvers, Excluded: excluded})
		if err != nil {
			return err
		}
		if len(people) == 0 {
			return permanent("approval_no_approver")
		}
		id, err := q.CreateApproval(ctx, dbsql.CreateApprovalParams{
			WorkspaceID: in.Workspace, ExecutionID: in.ExecutionID, NodeID: in.NodeID, Title: in.Title, Message: in.Message,
			ApproverIds: in.Approvers, AllowRequester: in.AllowRequester, TimeoutHours: int32(in.TimeoutHours),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		jobs := make([]river.InsertManyParams, len(people))
		for i, user := range people {
			jobs[i] = river.InsertManyParams{Args: MailArgs{ApprovalID: id, UserID: user}, InsertOpts: &river.InsertOpts{MaxAttempts: 5}}
		}
		_, err = s.client.InsertManyTx(ctx, tx, jobs)
		return err
	})
}

// Outcome returns the step's result, ActionPending while nobody decided, or
// found=false when the request does not exist yet.
func (s *Service) Outcome(ctx context.Context, execution, node string) (result any, found bool, err error) {
	q := dbsql.New(s.pool)
	if err := q.ExpireApproval(ctx, dbsql.ExpireApprovalParams{ExecutionID: execution, NodeID: node}); err != nil {
		return nil, false, err
	}
	row, err := q.ApprovalOutcome(ctx, dbsql.ApprovalOutcomeParams{ExecutionID: execution, NodeID: node})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	switch row.State {
	case Approved, Rejected:
		return workflow.BranchResult{Branch: row.State, Output: map[string]any{
			"decision": row.State, "decidedBy": row.DecidedBy,
			"decidedAt": row.DecidedAt.Time.UTC().Format(time.RFC3339), "comment": row.Comment,
		}}, true, nil
	case expired:
		return nil, true, permanent("approval_expired")
	}
	left := time.Duration(row.RemainingSeconds * float64(time.Second))
	return nil, true, workflow.ActionPending{Delay: max(min(left, s.Recheck), time.Second)}
}

// Decide records the caller's decision and wakes the waiting execution.
func (s *Service) Decide(ctx context.Context, actor auth.Identity, id, decision, comment string) error {
	comment = strings.TrimSpace(strings.ReplaceAll(comment, "\x00", ""))
	if (decision != Approved && decision != Rejected) || !utf8.ValidString(comment) || utf8.RuneCountInString(comment) > MaxComment {
		return ErrInvalid
	}
	if decision == Rejected && comment == "" {
		return ErrCommentRequired
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		row, err := q.LockApproval(ctx, dbsql.LockApprovalParams{WorkspaceID: actor.WorkspaceID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		named := slices.Contains(row.ApproverIds, actor.UserID)
		if !named && (len(row.ApproverIds) > 0 || actor.Role != "Administrator") {
			return ErrNotApprover
		}
		if !row.AllowRequester && row.Requester == actor.UserID {
			return ErrOwnRequest
		}
		if row.State != open || row.Expired || row.ExecutionStatus != "running" {
			return ErrClosed
		}
		if err := q.DecideApproval(ctx, dbsql.DecideApprovalParams{ID: id, State: decision, Comment: comment, UserID: actor.UserID}); err != nil {
			return err
		}
		detail, err := json.Marshal(map[string]any{"approval": id, "comment": comment})
		if err != nil {
			return err
		}
		if err := q.AuditMember(ctx, dbsql.AuditMemberParams{
			WorkspaceID: actor.WorkspaceID, ActorID: auth.UUID(actor.UserID), Action: "approval." + decision, Detail: detail,
		}); err != nil {
			return err
		}
		// A job that is running right now is left alone and sees the decision
		// at its next check.
		if _, err := s.client.JobRetryTx(ctx, tx, row.JobID); errors.Is(err, rivertype.ErrNotFound) {
			return ErrClosed
		} else if err != nil {
			return err
		}
		return nil
	})
}

// Open is a request waiting for a decision. RequestedBy is empty when an event
// started the run or the account was deleted.
type Open struct {
	ID           string           `json:"id"`
	ExecutionID  string           `json:"executionId"`
	NodeID       string           `json:"nodeId"`
	WorkflowID   string           `json:"workflowId"`
	WorkflowName string           `json:"workflowName"`
	Title        string           `json:"title"`
	Message      string           `json:"message"`
	Trigger      workflow.Trigger `json:"trigger"`
	RequestedBy  string           `json:"requestedBy,omitempty"`
	CreatedAt    time.Time        `json:"createdAt"`
	ExpiresAt    time.Time        `json:"expiresAt"`
	CanDecide    bool             `json:"canDecide"`
}

// Decided is a recent decision. DecidedBy is empty once the account was deleted.
type Decided struct {
	ID           string    `json:"id"`
	ExecutionID  string    `json:"executionId"`
	NodeID       string    `json:"nodeId"`
	WorkflowID   string    `json:"workflowId"`
	WorkflowName string    `json:"workflowName"`
	Title        string    `json:"title"`
	Decision     string    `json:"decision"`
	Comment      string    `json:"comment,omitempty"`
	DecidedBy    string    `json:"decidedBy,omitempty"`
	DecidedAt    time.Time `json:"decidedAt"`
}

type List struct {
	Open   []Open    `json:"open"`
	Recent []Decided `json:"recent"`
}

func (s *Service) List(ctx context.Context, actor auth.Identity) (List, error) {
	q := dbsql.New(s.pool)
	result := List{Open: []Open{}, Recent: []Decided{}}
	waiting, err := q.ListOpenApprovals(ctx, dbsql.ListOpenApprovalsParams{
		WorkspaceID: actor.WorkspaceID, UserID: actor.UserID, Administrator: actor.Role == "Administrator",
	})
	if err != nil {
		return List{}, err
	}
	for _, row := range waiting {
		result.Open = append(result.Open, Open{
			ID: row.ID, ExecutionID: row.ExecutionID, NodeID: row.NodeID, WorkflowID: row.WorkflowID, WorkflowName: row.WorkflowName,
			Title: row.Title, Message: row.Message, RequestedBy: row.RequestedBy, CanDecide: row.CanDecide,
			Trigger:   workflow.Trigger{Kind: row.TriggerKind, Connector: row.TriggerConnector, Resource: row.TriggerResource},
			CreatedAt: row.CreatedAt.Time, ExpiresAt: row.ExpiresAt.Time,
		})
	}
	decided, err := q.ListDecidedApprovals(ctx, actor.WorkspaceID)
	if err != nil {
		return List{}, err
	}
	for _, row := range decided {
		result.Recent = append(result.Recent, Decided{
			ID: row.ID, ExecutionID: row.ExecutionID, NodeID: row.NodeID, WorkflowID: row.WorkflowID, WorkflowName: row.WorkflowName,
			Title: row.Title, Decision: row.State, Comment: row.Comment, DecidedBy: row.DecidedBy, DecidedAt: row.DecidedAt.Time,
		})
	}
	return result, nil
}
