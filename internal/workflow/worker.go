package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

type JobArgs struct {
	ExecutionID string `json:"executionId"`
}

func (JobArgs) Kind() string { return "workflow.execute.v1" }

// actionBudget is the job time an action needs: the longest call (an AI step's
// 50 seconds) and saving its result. The job timeout is one minute.
const actionBudget = 55 * time.Second

type Worker struct {
	river.WorkerDefaults[JobArgs]
	Pool *pgxpool.Pool
}

type checkpoint struct {
	plan     []compiledNode
	input    map[string]any
	rawInput json.RawMessage
	next     int
	stored   int
	results  map[string]nodeResult
}

type nodeResult struct {
	status string
	branch string
	value  any
}

func (w *Worker) Work(ctx context.Context, job *river.Job[JobArgs]) error {
	run := checkpoint{}
	lock := func(ctx context.Context, q *dbsql.Queries) (dbsql.WorkflowExecution, bool, error) {
		row, err := q.LockWorkflowExecution(ctx, dbsql.LockWorkflowExecutionParams{ID: job.Args.ExecutionID, JobID: job.ID})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Status != queued && row.Status != running) {
			return row, true, nil
		}
		if err != nil {
			return row, false, err
		}
		return row, false, run.restore(ctx, q, row)
	}
	first := -1
	for {
		var done, handover bool
		var pending *pendingAction
		err := pgx.BeginFunc(ctx, w.Pool, func(tx pgx.Tx) error {
			q := dbsql.New(tx)
			row, finished, err := lock(ctx, q)
			if finished || err != nil {
				done = finished
				return err
			}
			if first < 0 {
				first = run.next
			}
			node := run.plan[run.next]
			if node.action != nil && run.shouldRun(node) {
				// Earlier steps used up part of this job's time. A new visit gives the
				// action a full one instead of cutting it off and repeating it.
				if deadline, ok := ctx.Deadline(); ok && run.next > first && time.Until(deadline) < actionBudget {
					handover = true
					return nil
				}
				// Side effects run outside the transaction; the attempt is committed first.
				pending, err = run.prepareAction(ctx, q, row, node)
				return err
			}
			done, err = run.step(ctx, q, row.ID)
			return err
		})
		if err != nil || done {
			return err
		}
		if handover {
			return river.JobSnooze(0)
		}
		if pending == nil {
			continue
		}
		started := time.Now()
		outcome := perform(ctx, pending)
		err = pgx.BeginFunc(ctx, w.Pool, func(tx pgx.Tx) error {
			q := dbsql.New(tx)
			row, finished, err := lock(ctx, q)
			if finished || err != nil {
				done = finished
				return err
			}
			if row.ID != pending.executionID || run.next != pending.position {
				return errors.New("workflow checkpoint moved during an action")
			}
			if outcome.waiting {
				return q.RecordActionWait(ctx, dbsql.RecordActionWaitParams{
					ExecutionID: row.ID, Position: int32(pending.position), LastError: outcome.errorCode,
				})
			}
			if outcome.retry != nil {
				return q.RecordActionOutcome(ctx, dbsql.RecordActionOutcomeParams{
					ExecutionID: row.ID, Position: int32(pending.position), State: outcome.state, LastError: outcome.errorCode,
				})
			}
			done, err = run.completeAction(ctx, q, pending, outcome, started)
			return err
		})
		if err != nil {
			return err
		}
		if outcome.retry != nil {
			// The attempt stays recorded; the next River attempt reconciles it.
			return outcome.retry
		}
		if done {
			return nil
		}
	}
}

func (c *checkpoint) restore(ctx context.Context, q *dbsql.Queries, row dbsql.WorkflowExecution) error {
	if c.plan == nil {
		version, err := q.GetWorkflowVersion(ctx, dbsql.GetWorkflowVersionParams{
			WorkspaceID: row.WorkspaceID, WorkflowID: row.WorkflowID, Version: row.Version,
		})
		if err != nil {
			return err
		}
		c.plan, err = compile(version.Definition)
		if err != nil {
			return errors.New("published workflow could not be compiled")
		}
		input, err := asCELValue(row.Input)
		if err != nil {
			return errors.New("stored workflow input is invalid")
		}
		c.input = input.(map[string]any)
		c.rawInput = row.Input
		c.results = make(map[string]nodeResult, len(c.plan))
	}
	if c.next != int(row.NextNode) {
		records, err := q.ListWorkflowNodeExecutions(ctx, row.ID)
		if err != nil {
			return err
		}
		if len(records) != int(row.NextNode) || len(records) >= len(c.plan) {
			return errors.New("invalid workflow checkpoint")
		}
		clear(c.results)
		c.stored = 0
		for i, record := range records {
			if c.plan[i].id != record.NodeID || int(record.Position) != i {
				return errors.New("invalid workflow checkpoint node")
			}
			if err := c.addResult(record.NodeID, record.Status, record.Branch, record.Output); err != nil {
				return err
			}
		}
		c.next = len(records)
	}
	return nil
}

func (c *checkpoint) step(ctx context.Context, q *dbsql.Queries, id string) (bool, error) {
	node := c.plan[c.next]
	now := time.Now()
	entry := dbsql.SaveWorkflowNodeExecutionParams{ExecutionID: id, Position: int32(c.next), NodeID: node.id, Status: skipped}
	if c.shouldRun(node) {
		entry.StartedAt = pgtype.Timestamptz{Time: now, Valid: true}
		entry.Output, entry.Branch, entry.ErrorCode = c.evaluate(ctx, node)
		entry.Status = succeeded
		if entry.ErrorCode != "" {
			entry.Status = failed
			c.handleFailure(node, &entry)
		}
	}
	entry.FinishedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	return c.record(ctx, q, entry, now)
}

// record stores a node result, advances the checkpoint and reports whether the execution ended.
func (c *checkpoint) record(ctx context.Context, q *dbsql.Queries, entry dbsql.SaveWorkflowNodeExecutionParams, started time.Time) (bool, error) {
	if err := c.addResult(entry.NodeID, entry.Status, entry.Branch, entry.Output); err != nil {
		return false, err
	}
	if err := q.SaveWorkflowNodeExecution(ctx, entry); err != nil {
		return false, err
	}
	c.next++
	status := running
	if entry.Status == failed && entry.Branch != errorBranch {
		status = failed
	} else if c.next == len(c.plan) {
		status = succeeded
	}
	return status != running, q.AdvanceWorkflowExecution(ctx, dbsql.AdvanceWorkflowExecutionParams{
		ID: entry.ExecutionID, ErrorCode: entry.ErrorCode, StartedAt: pgtype.Timestamptz{Time: started, Valid: true},
		NewStatus: status, StepFinishedAt: entry.FinishedAt,
	})
}

func (c *checkpoint) shouldRun(node compiledNode) bool {
	for _, edge := range node.incoming {
		source := c.results[edge.From]
		if source.status == succeeded && (edge.When == "" || edge.When == source.branch) {
			return true
		}
		if edge.When == errorBranch && handled(source.status, source.branch) {
			return true
		}
	}
	return len(node.incoming) == 0
}

func (c *checkpoint) evaluate(ctx context.Context, node compiledNode) (json.RawMessage, string, string) {
	if c.next == 0 {
		// The trigger is the first node. Preserve the JSON input, including number types.
		return c.rawInput, "", ""
	}
	evalCtx, cancel := context.WithTimeout(ctx, nodeEvalTimeout)
	defer cancel()
	value, branch, err := node.evaluate(evalCtx, c.variables(node))
	if err != nil {
		return nil, "", err.Error()
	}
	output, err := json.Marshal(value)
	if evalCtx.Err() != nil {
		return nil, "", errBudget.Error()
	}
	if err != nil || len(output) > maxOutputBytes || len(output)+c.stored > maxStoredBytes {
		return nil, "", errOutput.Error()
	}
	return output, branch, ""
}

// variables exposes the trigger input and the outputs of a node's succeeded ancestors.
func (c *checkpoint) variables(node compiledNode) map[string]any {
	nodes := make(map[string]any, len(node.ancestors))
	for _, id := range node.ancestors {
		if result := c.results[id]; result.status == succeeded || handled(result.status, result.branch) {
			nodes[id] = result.value
		}
	}
	return map[string]any{"input": c.input, "nodes": nodes}
}

func (c *checkpoint) addResult(id, status, branch string, output []byte) error {
	var value any
	if status == succeeded || handled(status, branch) {
		var err error
		value, err = asCELValue(output)
		if err != nil {
			return errors.New("stored workflow output is invalid")
		}
	}
	c.results[id] = nodeResult{status: status, branch: branch, value: value}
	c.stored += len(output)
	return nil
}

// handled reports a failure recorded as the result of a node that continues on error.
func handled(status, branch string) bool { return status == failed && branch == errorBranch }

// handleFailure turns a failed entry into the node's result when the node
// continues on error (ADR 0025): the error branch is taken and the output is
// {"error": code, "detail": earlier output}, so later steps can inspect it.
// The node keeps its failed status in the execution history.
func (c *checkpoint) handleFailure(node compiledNode, entry *dbsql.SaveWorkflowNodeExecutionParams) {
	if !node.continueOnError || entry.Status != failed {
		return
	}
	value := map[string]any{"error": entry.ErrorCode}
	if len(entry.Output) > 0 {
		value["detail"] = json.RawMessage(entry.Output)
	}
	output, ok := storable(value, c.stored)
	if !ok {
		output, _ = json.Marshal(map[string]any{"error": entry.ErrorCode})
	}
	entry.Branch, entry.Output = errorBranch, output
}
