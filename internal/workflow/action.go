package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/riverqueue/river"
)

// MaxActionAttempts bounds how often one side-effecting node is tried before
// its outcome is reported as uncertain and the execution fails.
const MaxActionAttempts = 5

// ActionCall is one side-effecting node invocation.
type ActionCall struct {
	Workspace      string
	ExecutionID    string
	NodeID         string
	IdempotencyKey string
	Params         map[string]any
	// Attempt counts invocations, starting at 1. Attempts after the first must
	// reconcile before writing again.
	Attempt int
}

// ActionHandler performs a node's external effect. Perform must not be called
// again for an attempt whose outcome is unknown; Reconcile reports whether an
// earlier attempt already took effect (and its output), so retries never
// repeat a write blindly.
type ActionHandler interface {
	Perform(ctx context.Context, call ActionCall) (any, error)
	Reconcile(ctx context.Context, call ActionCall) (output any, applied bool, err error)
}

// ActionError classifies an action failure.
type ActionError struct {
	Code string
	// Permanent failures end the node; retrying cannot help.
	Permanent bool
	// Uncertain means the write may have been applied.
	Uncertain bool
	// RetryAfter postpones the next attempt.
	RetryAfter time.Duration
	// Detail is stored as the failed node's output, for example the end of
	// a command's output.
	Detail any
}

func (e *ActionError) Error() string { return e.Code }

// BranchResult is an action output that also selects one of the branches the
// node type declares.
type BranchResult struct {
	Branch string
	Output any
}

// ActionPending means a durable external job is still running. Its handler
// must impose a deadline and reconcile the same job on every resume. Such
// visits do not count towards MaxActionAttempts.
type ActionPending struct{ Delay time.Duration }

func (ActionPending) Error() string { return "action_pending" }

type pendingAction struct {
	executionID string
	workspace   string
	position    int
	node        compiledNode
	call        ActionCall
	// tries is the number of invocations without the ones that only waited.
	tries int
}

// prepareAction records the attempt (evaluating the node's expressions only on
// the first visit, so retries use exactly the same request) and returns it.
func (c *checkpoint) prepareAction(ctx context.Context, q *dbsql.Queries, row dbsql.WorkflowExecution, node compiledNode) (*pendingAction, error) {
	key := fmt.Sprintf("bf:%s:%s", row.ID, node.id)
	attempt, err := q.GetActionAttempt(ctx, dbsql.GetActionAttemptParams{ExecutionID: row.ID, Position: int32(c.next)})
	if errors.Is(err, pgx.ErrNoRows) {
		evalCtx, cancel := context.WithTimeout(ctx, nodeEvalTimeout)
		value, _, evalErr := node.evaluate(evalCtx, c.variables(node))
		cancel()
		request, ok := value.(map[string]any)
		if evalErr == nil && !ok {
			evalErr = errOutput
		}
		if evalErr != nil {
			// Expression failures end the node without contacting the external
			// system and without an attempt record; re-evaluation is deterministic.
			return &pendingAction{executionID: row.ID, workspace: row.WorkspaceID, position: c.next, node: node,
				call: ActionCall{NodeID: node.id, IdempotencyKey: key, Params: map[string]any{"_evaluationError": evalErr.Error()}}}, nil
		}
		data, err := json.Marshal(request)
		if err != nil {
			return nil, err
		}
		attempt, err = q.CreateActionAttempt(ctx, dbsql.CreateActionAttemptParams{
			ExecutionID: row.ID, Position: int32(c.next), NodeID: node.id, IdempotencyKey: key, Request: data,
		})
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	var params map[string]any
	if err := json.Unmarshal(attempt.Request, &params); err != nil {
		return nil, err
	}
	count, err := q.BeginActionAttempt(ctx, dbsql.BeginActionAttemptParams{ExecutionID: row.ID, Position: int32(c.next)})
	if err != nil {
		return nil, err
	}
	return &pendingAction{executionID: row.ID, workspace: row.WorkspaceID, position: c.next, node: node, tries: int(count.Attempts - count.Waits), call: ActionCall{
		Workspace: row.WorkspaceID, ExecutionID: row.ID, NodeID: node.id, IdempotencyKey: key, Params: params, Attempt: int(count.Attempts),
	}}, nil
}

type actionOutcome struct {
	output    any
	branch    string
	errorCode string
	state     string
	retry     error
	// waiting: the external job is still running, which is not a failed try.
	waiting bool
}

// perform runs outside any database transaction.
func perform(ctx context.Context, p *pendingAction) actionOutcome {
	if message, ok := p.call.Params["_evaluationError"].(string); ok {
		return actionOutcome{errorCode: message, state: failed}
	}
	handler := p.node.action
	if p.call.Attempt > 1 {
		output, applied, err := handler.Reconcile(ctx, p.call)
		if err != nil {
			return classify(err, p.tries)
		}
		if applied {
			return completed(p.node, output)
		}
		if p.tries > MaxActionAttempts {
			return actionOutcome{errorCode: "action_outcome_uncertain", state: failed}
		}
	}
	output, err := handler.Perform(ctx, p.call)
	if err != nil {
		return classify(err, p.tries)
	}
	return completed(p.node, output)
}

func completed(node compiledNode, output any) actionOutcome {
	result, ok := output.(BranchResult)
	if !ok {
		return actionOutcome{output: output, state: succeeded}
	}
	if !slices.Contains(node.branches, result.Branch) {
		return actionOutcome{errorCode: "action_branch_unknown", state: failed}
	}
	return actionOutcome{output: result.Output, branch: result.Branch, state: succeeded}
}

func classify(err error, attempt int) actionOutcome {
	var pending ActionPending
	if errors.As(err, &pending) {
		return actionOutcome{errorCode: pending.Error(), state: "pending", waiting: true, retry: river.JobSnooze(pending.Delay)}
	}
	var action *ActionError
	if !errors.As(err, &action) {
		action = &ActionError{Code: "action_failed", Uncertain: true}
	}
	switch {
	case action.Permanent:
		return actionOutcome{errorCode: action.Code, state: failed, output: action.Detail}
	case attempt >= MaxActionAttempts:
		return actionOutcome{errorCode: "action_outcome_uncertain", state: failed}
	case action.RetryAfter > 0:
		return actionOutcome{errorCode: action.Code, state: "pending", retry: river.JobSnooze(action.RetryAfter)}
	case action.Uncertain:
		return actionOutcome{errorCode: action.Code, state: "uncertain", retry: errors.New(action.Code)}
	default:
		return actionOutcome{errorCode: action.Code, state: "pending", retry: errors.New(action.Code)}
	}
}

// completeAction stores the node result and advances, like step does for pure nodes.
func (c *checkpoint) completeAction(ctx context.Context, q *dbsql.Queries, p *pendingAction, outcome actionOutcome, started time.Time) (bool, error) {
	entry := dbsql.SaveWorkflowNodeExecutionParams{
		ExecutionID: p.executionID, Position: int32(p.position), NodeID: p.node.id, Status: outcome.state,
		StartedAt: pgtype.Timestamptz{Time: started, Valid: true}, FinishedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}
	if outcome.state == succeeded {
		output, err := json.Marshal(outcome.output)
		if err != nil || len(output) > maxOutputBytes || len(output)+c.stored > maxStoredBytes {
			entry.Status, entry.ErrorCode = failed, errOutput.Error()
		} else {
			entry.Output, entry.Branch = output, outcome.branch
		}
	} else {
		entry.ErrorCode = outcome.errorCode
		if outcome.state == failed && outcome.output != nil {
			if output, err := json.Marshal(outcome.output); err == nil && len(output) <= maxOutputBytes && len(output)+c.stored <= maxStoredBytes {
				entry.Output = output
			}
		}
	}
	if err := q.RecordActionOutcome(ctx, dbsql.RecordActionOutcomeParams{
		ExecutionID: p.executionID, Position: int32(p.position), State: entry.Status, LastError: entry.ErrorCode, Response: entry.Output,
	}); err != nil {
		return false, err
	}
	c.handleFailure(p.node, &entry)
	return c.record(ctx, q, entry, started)
}
