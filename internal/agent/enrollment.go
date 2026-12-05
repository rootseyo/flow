package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
)

var (
	ErrInvalid  = errors.New("agent_invalid_registration")
	ErrConflict = errors.New("agent_registration_conflict")
	ErrDisabled = errors.New("agent_enrollment_disabled")
	ErrNotFound = errors.New("agent_not_found")
	// ErrCommandsUnavailable means the agent is offline or its host does not
	// allow remote commands.
	ErrCommandsUnavailable = errors.New("agent_commands_unavailable")
)

type Status struct {
	Name         string     `json:"name"`
	Tasks        []string   `json:"tasks"`
	Online       bool       `json:"online"`
	LastSeen     *time.Time `json:"lastSeen"`
	Platform     string     `json:"platform"`
	Architecture string     `json:"architecture"`
	Version      string     `json:"version"`
	Commands     bool       `json:"commands"`
}

func (m *Master) List(ctx context.Context, workspace string) ([]Status, error) {
	var identities = make(map[string]identity)
	q := dbsql.New(m.pool)
	if m.managed {
		rows, err := q.ListRegisteredAgents(ctx, workspace)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			identities[row.Name] = identity{Tasks: row.Tasks, digest: row.Digest}
		}
	} else {
		for name, entry := range m.agents {
			if entry.Workspace == workspace {
				identities[name] = entry
			}
		}
	}
	items := make([]Status, 0, len(identities))
	if len(identities) == 0 {
		return items, nil
	}
	presence, err := q.ListAgentPresence(ctx, workspace)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]dbsql.ListAgentPresenceRow, len(presence))
	for _, row := range presence {
		byName[row.Name] = row
	}
	for name, entry := range identities {
		item := Status{Name: name, Tasks: entry.Tasks}
		if row, ok := byName[name]; ok && bytes.Equal(row.Digest, entry.digest) {
			item.Online, item.Platform, item.Architecture = row.Online, row.Platform, row.Architecture
			item.Version, item.Commands = row.Version, row.Commands
			item.LastSeen = &row.LastSeen.Time
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b Status) int { return strings.Compare(a.Name, b.Name) })
	return items, nil
}

func (m *Master) Register(ctx context.Context, workspace, name, hash string, tasks []string) error {
	if !m.managed {
		return ErrDisabled
	}
	digest, err := hex.DecodeString(hash)
	if err != nil || len(digest) != 32 || !protocol.ValidName(name) || len(tasks) == 0 || len(tasks) > 32 {
		return ErrInvalid
	}
	seen := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		if !protocol.ValidName(task) || seen[task] {
			return ErrInvalid
		}
		seen[task] = true
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.LockAgent(ctx, workspace); err != nil {
			return err
		}
		count, err := q.RegisterAgent(ctx, dbsql.RegisterAgentParams{
			WorkspaceID: workspace, Name: name, Digest: digest, Tasks: tasks,
		})
		if err == nil && count != 1 {
			return ErrConflict
		}
		return err
	})
}

func (m *Master) Revoke(ctx context.Context, workspace, name string) error {
	if !m.managed {
		return ErrDisabled
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.LockAgent(ctx, workspace); err != nil {
			return err
		}
		count, err := q.RevokeAgent(ctx, dbsql.RevokeAgentParams{WorkspaceID: workspace, Name: name})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrNotFound
		}
		return q.DeleteAgentPresence(ctx, dbsql.DeleteAgentPresenceParams{WorkspaceID: workspace, Name: name})
	})
}

// Run is one task or command an agent was asked to execute.
type Run struct {
	ID          string     `json:"id"`
	Task        string     `json:"task,omitempty"`
	Command     string     `json:"command,omitempty"`
	Workflow    bool       `json:"workflow"`
	State       string     `json:"state"`
	ExitCode    *int32     `json:"exitCode"`
	Output      string     `json:"output"`
	RequestedAt time.Time  `json:"requestedAt"`
	StartedAt   *time.Time `json:"startedAt"`
	FinishedAt  *time.Time `json:"finishedAt"`
}

// RunCommand queues a shell command for an online agent whose host allows
// remote commands, and returns the run ID.
func (m *Master) RunCommand(ctx context.Context, workspace, user, name, command string) (string, error) {
	if !protocol.ValidCommand(command) {
		return "", ErrInvalid
	}
	var id string
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		entry, digest, ok, err := m.lookup(ctx, q, workspace, name)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		presence, err := q.AgentCommandPresence(ctx, dbsql.AgentCommandPresenceParams{WorkspaceID: workspace, Name: name, Digest: entry.digest})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!presence.Commands || !presence.Online)) {
			return ErrCommandsUnavailable
		}
		if err != nil {
			return err
		}
		if id, err = q.EnqueueAgentCommand(ctx, dbsql.EnqueueAgentCommandParams{
			WorkspaceID: workspace, Agent: name, Command: text(command), CredentialDigest: digest, RequestedBy: uuid(user),
		}); err != nil {
			return err
		}
		return q.PruneAgentCommands(ctx, dbsql.PruneAgentCommandsParams{WorkspaceID: workspace, Agent: name})
	})
	return id, err
}

// Runs lists an agent's recent runs, newest first.
func (m *Master) Runs(ctx context.Context, workspace, name string) ([]Run, error) {
	q := dbsql.New(m.pool)
	if _, _, ok, err := m.lookup(ctx, q, workspace, name); err != nil || !ok {
		if err == nil {
			err = ErrNotFound
		}
		return nil, err
	}
	rows, err := q.ListAgentRuns(ctx, dbsql.ListAgentRunsParams{WorkspaceID: workspace, Agent: name})
	if err != nil {
		return nil, err
	}
	runs := make([]Run, 0, len(rows))
	for _, row := range rows {
		run := Run{
			ID: row.ID, Task: row.Task.String, Command: row.Command.String, Workflow: row.ExecutionID.Valid,
			Output: row.Output.String, RequestedAt: row.RequestedAt.Time, State: runState(row),
		}
		if row.Result.Valid && row.Result.Int32 >= 0 {
			run.ExitCode = &row.Result.Int32
		}
		if row.StartedAt.Valid {
			run.StartedAt = &row.StartedAt.Time
		}
		if row.FinishedAt.Valid {
			run.FinishedAt = &row.FinishedAt.Time
		}
		runs = append(runs, run)
	}
	return runs, nil
}

func runState(row dbsql.ListAgentRunsRow) string {
	switch {
	case row.Result.Valid && row.Result.Int32 == 0:
		return "succeeded"
	case row.Result.Valid && row.Result.Int32 == -1:
		return "timed_out"
	case row.Result.Valid && row.Result.Int32 == -2:
		return "rejected"
	case row.Result.Valid:
		return "failed"
	case row.Expired && row.Claimed:
		return "unknown"
	case row.Expired:
		return "not_claimed"
	case row.Claimed:
		return "running"
	default:
		return "queued"
	}
}
