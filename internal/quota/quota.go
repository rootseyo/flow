// Package quota enforces per-workspace usage limits for hosted operation (ADR 0017).
//
// Limits apply to every workspace of an installation and are read from the
// environment; zero means unlimited, which keeps existing installations
// unchanged. Checks run inside the caller's transaction after the workspace
// row is locked, so concurrent requests cannot both pass the last free slot.
package quota

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
)

// Limits are the per-workspace maximums; zero means unlimited.
type Limits struct {
	Connections       int `json:"connections"`
	ActiveWorkflows   int `json:"activeWorkflows"`
	MonthlyExecutions int `json:"monthlyExecutions"`
}

// Exceeded reports which limit a request would exceed. Its message is the
// stable API error code.
type Exceeded struct{ Code string }

func (e Exceeded) Error() string { return e.Code }

const (
	ConnectionLimit = "connection_limit_reached"
	ActivationLimit = "active_workflow_limit_reached"
	ExecutionLimit  = "execution_limit_reached"
)

// FromEnvironment reads BRIGHTFLOW_LIMIT_CONNECTIONS,
// BRIGHTFLOW_LIMIT_ACTIVE_WORKFLOWS and BRIGHTFLOW_LIMIT_MONTHLY_EXECUTIONS.
func FromEnvironment() (Limits, error) {
	var limits Limits
	for _, item := range []struct {
		key   string
		value *int
	}{
		{"BRIGHTFLOW_LIMIT_CONNECTIONS", &limits.Connections},
		{"BRIGHTFLOW_LIMIT_ACTIVE_WORKFLOWS", &limits.ActiveWorkflows},
		{"BRIGHTFLOW_LIMIT_MONTHLY_EXECUTIONS", &limits.MonthlyExecutions},
	} {
		raw := os.Getenv(item.key)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 100_000_000 {
			return Limits{}, fmt.Errorf("%s must be a whole number from 0 (unlimited) to 100000000", item.key)
		}
		*item.value = n
	}
	return limits, nil
}

func lock(ctx context.Context, q *dbsql.Queries, workspace string) error {
	_, err := q.LockWorkspaceForLimits(ctx, workspace)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("workspace not found")
	}
	return err
}

// CheckNewConnection fails when the workspace already has the maximum number of connections.
func (l Limits) CheckNewConnection(ctx context.Context, q *dbsql.Queries, workspace string) error {
	if l.Connections <= 0 {
		return nil
	}
	if err := lock(ctx, q, workspace); err != nil {
		return err
	}
	count, err := q.CountWorkspaceConnections(ctx, workspace)
	if err != nil {
		return err
	}
	if count >= int64(l.Connections) {
		return Exceeded{ConnectionLimit}
	}
	return nil
}

// CheckActivation fails when activating workflowID would exceed the number of
// active workflows. Re-activating an active workflow never fails.
func (l Limits) CheckActivation(ctx context.Context, q *dbsql.Queries, workspace, workflowID string) error {
	if l.ActiveWorkflows <= 0 {
		return nil
	}
	if err := lock(ctx, q, workspace); err != nil {
		return err
	}
	count, err := q.CountOtherActiveWorkflows(ctx, dbsql.CountOtherActiveWorkflowsParams{WorkspaceID: workspace, WorkflowID: workflowID})
	if err != nil {
		return err
	}
	if int(count) >= l.ActiveWorkflows {
		return Exceeded{ActivationLimit}
	}
	return nil
}

// ReserveExecution counts one execution in the workspace's current month and
// returns Exceeded when the monthly limit has been reached. Executions are
// counted even when unlimited, so usage can be reported.
func (l Limits) ReserveExecution(ctx context.Context, q *dbsql.Queries, workspace string) error {
	_, err := q.ReserveExecution(ctx, dbsql.ReserveExecutionParams{WorkspaceID: workspace, MonthlyLimit: int32(l.MonthlyExecutions)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Exceeded{ExecutionLimit}
	}
	return err
}

// Usage is a workspace's current consumption next to its limits.
type Usage struct {
	Limits            Limits `json:"limits"`
	Connections       int    `json:"connections"`
	ActiveWorkflows   int    `json:"activeWorkflows"`
	MonthlyExecutions int    `json:"monthlyExecutions"`
}

func (l Limits) Usage(ctx context.Context, q *dbsql.Queries, workspace string) (Usage, error) {
	connections, err := q.CountWorkspaceConnections(ctx, workspace)
	if err != nil {
		return Usage{}, err
	}
	active, err := q.CountActiveWorkflows(ctx, workspace)
	if err != nil {
		return Usage{}, err
	}
	executions, err := q.MonthlyExecutions(ctx, workspace)
	if err != nil {
		return Usage{}, err
	}
	return Usage{Limits: l, Connections: int(connections), ActiveWorkflows: int(active), MonthlyExecutions: int(executions)}, nil
}
