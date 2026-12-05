package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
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
	Labels       []string   `json:"labels"`
	Online       bool       `json:"online"`
	LastSeen     *time.Time `json:"lastSeen"`
	Platform     string     `json:"platform"`
	Architecture string     `json:"architecture"`
	Version      string     `json:"version"`
	Commands     bool       `json:"commands"`
	// Enrolling means an unused enrollment code is open for the agent.
	Enrolling bool `json:"enrolling"`
}

func (m *Master) List(ctx context.Context, workspace string) ([]Status, error) {
	var identities = make(map[string]identity)
	enrolling := make(map[string]bool)
	q := dbsql.New(m.pool)
	if m.managed {
		rows, err := q.ListRegisteredAgents(ctx, workspace)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			identities[row.Name] = identity{Tasks: row.Tasks, Labels: row.Labels, digest: row.Digest}
			enrolling[row.Name] = row.EnrollmentOpen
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
		labels := entry.Labels
		if labels == nil {
			labels = []string{}
		}
		item := Status{Name: name, Tasks: entry.Tasks, Labels: labels, Enrolling: enrolling[name]}
		if row, ok := byName[name]; ok && entry.digest != nil && bytes.Equal(row.Digest, entry.digest) {
			item.Online, item.Platform, item.Architecture = row.Online, row.Platform, row.Architecture
			item.Version, item.Commands = row.Version, row.Commands
			item.LastSeen = &row.LastSeen.Time
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b Status) int { return strings.Compare(a.Name, b.Name) })
	return items, nil
}

// Registration describes a new agent with TokenHash, for a connection file
// the browser made, CodeHash, for a one-hour enrollment code the install
// script exchanges for a new credential, or both.
type Registration struct {
	Name      string
	TokenHash string
	CodeHash  string
	Tasks     []string
	Labels    []string
}

func decodeHash(hash string) ([]byte, bool) {
	digest, err := hex.DecodeString(hash)
	return digest, err == nil && len(digest) == 32
}

func validNames(names []string, limit int, required bool) bool {
	if len(names) > limit || (required && len(names) == 0) {
		return false
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !protocol.ValidName(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

// audit records an administrator's agent action in the workspace audit log.
func audit(ctx context.Context, q *dbsql.Queries, workspace, actor, action string, detail map[string]any) error {
	data, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.AuditAgent(ctx, dbsql.AuditAgentParams{WorkspaceID: workspace, ActorID: uuid(actor), Action: action, Detail: data})
}

func (m *Master) Register(ctx context.Context, workspace, actor string, in Registration) error {
	if !m.managed {
		return ErrDisabled
	}
	var digest, code []byte
	ok := protocol.ValidName(in.Name) && validNames(in.Tasks, 32, true) && validNames(in.Labels, 16, false)
	if in.TokenHash == "" && in.CodeHash == "" {
		ok = false
	}
	if in.TokenHash != "" {
		digest, ok = decodeHashAnd(in.TokenHash, ok)
	}
	if in.CodeHash != "" {
		code, ok = decodeHashAnd(in.CodeHash, ok)
	}
	if !ok {
		return ErrInvalid
	}
	if in.Labels == nil {
		in.Labels = []string{}
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.LockAgent(ctx, workspace); err != nil {
			return err
		}
		count, err := q.RegisterAgent(ctx, dbsql.RegisterAgentParams{
			WorkspaceID: workspace, Name: in.Name, Digest: digest, EnrollmentDigest: code, Tasks: in.Tasks, Labels: in.Labels,
		})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrConflict
		}
		return audit(ctx, q, workspace, actor, "agent.registered", map[string]any{"agent": in.Name, "labels": in.Labels})
	})
}

func decodeHashAnd(hash string, ok bool) ([]byte, bool) {
	digest, valid := decodeHash(hash)
	return digest, ok && valid
}

// Reissue opens a new one-hour enrollment code for a registered agent, to
// reinstall it or recover a lost credential. The current credential keeps
// working until the code is used.
func (m *Master) Reissue(ctx context.Context, workspace, actor, name, codeHash string) error {
	if !m.managed {
		return ErrDisabled
	}
	code, ok := decodeHash(codeHash)
	if !ok || !protocol.ValidName(name) {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		count, err := q.ReissueAgentEnrollment(ctx, dbsql.ReissueAgentEnrollmentParams{WorkspaceID: workspace, Name: name, EnrollmentDigest: code})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrNotFound
		}
		return audit(ctx, q, workspace, actor, "agent.enrollment_reissued", map[string]any{"agent": name})
	})
}

// SetLabels replaces an agent's labels.
func (m *Master) SetLabels(ctx context.Context, workspace, actor, name string, labels []string) error {
	if !m.managed {
		return ErrDisabled
	}
	if !validNames(labels, 16, false) {
		return ErrInvalid
	}
	if labels == nil {
		labels = []string{}
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		count, err := q.SetAgentLabels(ctx, dbsql.SetAgentLabelsParams{WorkspaceID: workspace, Name: name, Labels: labels})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrNotFound
		}
		return audit(ctx, q, workspace, actor, "agent.labels_changed", map[string]any{"agent": name, "labels": labels})
	})
}

func (m *Master) Revoke(ctx context.Context, workspace, actor, name string) error {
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
		if err := q.DeleteAgentPresence(ctx, dbsql.DeleteAgentPresenceParams{WorkspaceID: workspace, Name: name}); err != nil {
			return err
		}
		return audit(ctx, q, workspace, actor, "agent.revoked", map[string]any{"agent": name})
	})
}

// Run is one task or command an agent was asked to execute.
type Run struct {
	ID          string     `json:"id"`
	Task        string     `json:"task,omitempty"`
	Command     string     `json:"command,omitempty"`
	Label       string     `json:"label,omitempty"`
	Workflow    bool       `json:"workflow"`
	RequestedBy string     `json:"requestedBy,omitempty"`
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
		if entry.digest == nil {
			return ErrCommandsUnavailable
		}
		presence, err := q.AgentCommandPresence(ctx, dbsql.AgentCommandPresenceParams{WorkspaceID: workspace, Name: name, Digest: entry.digest})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!presence.Commands || !presence.Online)) {
			return ErrCommandsUnavailable
		}
		if err != nil {
			return err
		}
		if id, err = q.EnqueueAgentCommand(ctx, dbsql.EnqueueAgentCommandParams{
			WorkspaceID: workspace, Agent: text(name), Command: text(command), CredentialDigest: digest, RequestedBy: uuid(user),
		}); err != nil {
			return err
		}
		if err := q.PruneAgentCommands(ctx, dbsql.PruneAgentCommandsParams{WorkspaceID: workspace, Agent: text(name)}); err != nil {
			return err
		}
		return audit(ctx, q, workspace, user, "agent.command_run", map[string]any{"agent": name, "run": id, "command": command})
	})
	return id, err
}

// Cancel ends a queued run, or asks the agent to stop a running one.
func (m *Master) Cancel(ctx context.Context, workspace, user, name, id string) error {
	var run pgtype.UUID
	if run.Scan(id) != nil || !run.Valid {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if _, err := q.CancelAgentRun(ctx, dbsql.CancelAgentRunParams{WorkspaceID: workspace, Agent: text(name), ID: id}); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return audit(ctx, q, workspace, user, "agent.run_cancelled", map[string]any{"agent": name, "run": id})
	})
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
	rows, err := q.ListAgentRuns(ctx, dbsql.ListAgentRunsParams{WorkspaceID: workspace, Agent: text(name)})
	if err != nil {
		return nil, err
	}
	runs := make([]Run, 0, len(rows))
	for _, row := range rows {
		runs = append(runs, runFromRow(row))
	}
	return runs, nil
}

func runFromRow(row dbsql.ListAgentRunsRow) Run {
	run := Run{
		ID: row.ID, Task: row.Task.String, Command: row.Command.String, Label: row.Label.String,
		Workflow: row.ExecutionID.Valid, RequestedBy: row.RequestedBy,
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
	return run
}

func runState(row dbsql.ListAgentRunsRow) string {
	switch {
	case row.Result.Valid && row.Result.Int32 == 0:
		return "succeeded"
	case row.Result.Valid && row.Result.Int32 == -1:
		return "timed_out"
	case row.Result.Valid && row.Result.Int32 == -2:
		return "rejected"
	case row.Result.Valid && row.Result.Int32 == -4:
		return "cancelled"
	case row.Result.Valid:
		return "failed"
	case row.Expired && row.Claimed:
		return "unknown"
	case row.Expired:
		return "not_claimed"
	case row.Claimed && row.CancelRequested:
		return "cancelling"
	case row.Claimed:
		return "running"
	default:
		return "queued"
	}
}
