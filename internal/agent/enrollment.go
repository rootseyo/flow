package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval"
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
	// ErrApproval means a command lacks a valid passkey approval from a
	// workspace signer; ErrApprovalUsed that its run was already queued.
	ErrApproval     = errors.New("agent_approval_invalid")
	ErrApprovalUsed = errors.New("agent_approval_used")
	// ErrPremiumRequired means the workspace's plan does not include machine agents.
	ErrPremiumRequired = errors.New("premium_required")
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
	if err := m.requirePremium(ctx, workspace); err != nil {
		return err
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
	if err := m.requirePremium(ctx, workspace); err != nil {
		return err
	}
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

// SetTasks replaces the named tasks the server lets workflows request from
// the agent. The agent still runs only tasks its own configuration defines.
func (m *Master) SetTasks(ctx context.Context, workspace, actor, name string, tasks []string) error {
	if !m.managed {
		return ErrDisabled
	}
	if !validNames(tasks, 32, true) {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		count, err := q.SetAgentTasks(ctx, dbsql.SetAgentTasksParams{WorkspaceID: workspace, Name: name, Tasks: tasks})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrNotFound
		}
		return audit(ctx, q, workspace, actor, "agent.tasks_changed", map[string]any{"agent": name, "tasks": tasks})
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

// RunCommand queues a command an administrator approved with a passkey for
// an online agent whose host allows remote commands, and returns the run ID,
// which the approval names. origin is the master's HTTPS origin the browser
// signed for. The agent verifies the approval again with its pinned signers.
func (m *Master) RunCommand(ctx context.Context, workspace, user, name, origin string, signed approval.Approval) (string, error) {
	if err := m.requirePremium(ctx, workspace); err != nil {
		return "", err
	}
	var id string
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		signers, err := m.signers(ctx, q, workspace)
		if err != nil {
			return err
		}
		payload, _, err := approval.Verify(signed, origin, signers)
		if err != nil || payload.Type != approval.TypeRun || len(payload.Steps) != 1 {
			return ErrApproval
		}
		command := payload.Steps[0].Command
		var run pgtype.UUID
		if run.Scan(payload.ID) != nil || !run.Valid || !protocol.ValidCommand(command) ||
			!payload.Covers(payload.ID, name, nil, command, time.Now()) {
			return ErrApproval
		}
		id = run.String()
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
		data, err := json.Marshal(signed)
		if err != nil {
			return err
		}
		count, err := q.EnqueueAgentCommand(ctx, dbsql.EnqueueAgentCommandParams{
			ID: id, WorkspaceID: workspace, Agent: text(name), Command: text(command), CredentialDigest: digest,
			RequestedBy: uuid(user), Approval: data,
		})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrApprovalUsed
		}
		if err := q.PruneAgentCommands(ctx, dbsql.PruneAgentCommandsParams{WorkspaceID: workspace, Agent: text(name)}); err != nil {
			return err
		}
		return audit(ctx, q, workspace, user, "agent.command_run", map[string]any{"agent": name, "run": id, "command": command})
	})
	return id, err
}

func (m *Master) signers(ctx context.Context, q *dbsql.Queries, workspace string) ([]approval.Signer, error) {
	rows, err := q.ListAgentSigners(ctx, workspace)
	if err != nil {
		return nil, err
	}
	signers := make([]approval.Signer, len(rows))
	for i, row := range rows {
		signers[i] = row.PublicKey
	}
	return signers, nil
}

// Signer is a passkey administrators sign commands with.
type Signer struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Owner        string    `json:"owner"`
	Mine         bool      `json:"mine"`
	CredentialID string    `json:"credentialId"`
	PublicKey    string    `json:"publicKey"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Signers lists the workspace's command signers.
func (m *Master) Signers(ctx context.Context, workspace, user string) ([]Signer, error) {
	rows, err := dbsql.New(m.pool).ListAgentSigners(ctx, workspace)
	if err != nil {
		return nil, err
	}
	signers := make([]Signer, 0, len(rows))
	for _, row := range rows {
		signers = append(signers, Signer{
			ID: row.ID, Name: row.Name, Owner: row.Owner, Mine: row.UserID.Valid && row.UserID.String() == user,
			CredentialID: base64.RawURLEncoding.EncodeToString(row.CredentialID),
			PublicKey:    base64.StdEncoding.EncodeToString(row.PublicKey), CreatedAt: row.CreatedAt.Time,
		})
	}
	return signers, nil
}

// AddSigner registers the caller's passkey as a command signer.
func (m *Master) AddSigner(ctx context.Context, workspace, user, name, credentialID, publicKey string) error {
	key, err := approval.ParseSigner(publicKey)
	credential, credentialErr := base64.RawURLEncoding.DecodeString(credentialID)
	name = strings.TrimSpace(name)
	if err != nil || credentialErr != nil || len(credential) == 0 || len(credential) > 1023 || name == "" || len(name) > 100 || len(key) > 1024 {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if _, err := q.AddAgentSigner(ctx, dbsql.AddAgentSignerParams{
			WorkspaceID: workspace, UserID: uuid(user), Name: name, CredentialID: credential, PublicKey: key,
		}); errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		} else if err != nil {
			return err
		}
		return audit(ctx, q, workspace, user, "agent.signer_added", map[string]any{"name": name})
	})
}

// RemoveSigner removes a signer from the list used for new install commands.
// Agents installed with it keep trusting it until they are reinstalled.
func (m *Master) RemoveSigner(ctx context.Context, workspace, user, id string) error {
	var signer pgtype.UUID
	if signer.Scan(id) != nil || !signer.Valid {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		count, err := q.DeleteAgentSigner(ctx, dbsql.DeleteAgentSignerParams{WorkspaceID: workspace, ID: id})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrNotFound
		}
		return audit(ctx, q, workspace, user, "agent.signer_removed", map[string]any{"signer": id})
	})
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
