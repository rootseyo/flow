package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Prefix = protocol.Prefix

type identity struct {
	Workspace string   `json:"workspace"`
	TokenHash string   `json:"tokenSha256"`
	Tasks     []string `json:"tasks"`
	Labels    []string `json:"labels"`
	digest    []byte
}

type Master struct {
	pool    *pgxpool.Pool
	agents  map[string]identity
	managed bool
	// PremiumOnly limits registering agents, running commands and agent
	// workflow steps to workspaces on the premium plan (ADR 0028).
	PremiumOnly bool
}

// Premium reports whether the workspace may use machine agents.
func (m *Master) Premium(ctx context.Context, workspace string) (bool, error) {
	if !m.PremiumOnly {
		return true, nil
	}
	plan, err := dbsql.New(m.pool).WorkspacePlan(ctx, workspace)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return plan == "premium", err
}

func (m *Master) requirePremium(ctx context.Context, workspace string) error {
	ok, err := m.Premium(ctx, workspace)
	if err == nil && !ok {
		err = ErrPremiumRequired
	}
	return err
}

func LoadMaster(pool *pgxpool.Pool, path string) (*Master, error) {
	m := &Master{pool: pool}
	if path == "" {
		return m, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("could not read agent registry")
	}
	if json.Unmarshal(data, &m.agents) != nil || len(m.agents) == 0 {
		return nil, errors.New("invalid agent registry")
	}
	seen := make(map[[sha256.Size]byte]bool)
	for name, entry := range m.agents {
		var workspace pgtype.UUID
		hash, err := hex.DecodeString(entry.TokenHash)
		if !protocol.ValidName(name) || workspace.Scan(entry.Workspace) != nil || !workspace.Valid ||
			err != nil || len(hash) != sha256.Size || len(entry.Tasks) == 0 {
			return nil, errors.New("invalid agent registry entry")
		}
		if seen[[sha256.Size]byte(hash)] {
			return nil, errors.New("agent registry tokens must be unique")
		}
		seen[[sha256.Size]byte(hash)] = true
		for _, task := range append(slices.Clone(entry.Tasks), entry.Labels...) {
			if !protocol.ValidName(task) {
				return nil, errors.New("invalid agent task or label name")
			}
		}
		entry.Workspace = workspace.String()
		entry.digest = hash
		m.agents[name] = entry
	}
	return m, nil
}

func (m *Master) Mode() string {
	if m.managed {
		return "managed"
	}
	if len(m.agents) != 0 {
		return "registry"
	}
	return "disabled"
}

func (m *Master) EnableEnrollment() error {
	if len(m.agents) != 0 {
		return errors.New("agent enrollment and a static agent registry cannot be used together")
	}
	m.managed = true
	return nil
}

func (m *Master) Extension() workflow.Extension {
	return workflow.Extension{
		Type: "agent.run",
		// A step runs on one named agent or on any agent with a label, either
		// a task named in the agent's local configuration or, on hosts that
		// allow it, a fixed shell command.
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` +
			`"agent":{"type":"string","pattern":"` + protocol.NamePattern + `"},` +
			`"label":{"type":"string","pattern":"` + protocol.NamePattern + `"},` +
			`"task":{"type":"string","pattern":"` + protocol.NamePattern + `"},` +
			`"command":{"type":"string","minLength":1,"maxLength":` + strconv.Itoa(protocol.MaxCommand) + `},` +
			// The editor adds the administrator's passkey approval of the
			// workflow's commands when publishing; agents check it.
			`"approval":{"type":"object","x-hidden":true}}}`),
		Validate: func(config map[string]any) error {
			agent, _ := config["agent"].(string)
			label, _ := config["label"].(string)
			if (agent == "") == (label == "") {
				return errors.New("agent step requires either an agent or a label")
			}
			task, hasTask := config["task"].(string)
			command, hasCommand := config["command"].(string)
			if hasTask == hasCommand || (hasTask && task == "") || (hasCommand && !protocol.ValidCommand(command)) {
				return errors.New("agent step requires either a task or a command")
			}
			return nil
		},
		AdministratorOnly: func(config map[string]any) bool {
			_, command := config["command"]
			return command
		},
		Reservable: true,
		Action:     m,
	}
}

// lookup returns the agent identity a workspace may address, with the
// credential digest that binds its jobs in managed mode.
func (m *Master) lookup(ctx context.Context, q *dbsql.Queries, workspace, name string) (identity, []byte, bool, error) {
	if !m.managed {
		entry, ok := m.agents[name]
		return entry, nil, ok && entry.Workspace == workspace, nil
	}
	row, err := q.RegisteredAgent(ctx, dbsql.RegisteredAgentParams{WorkspaceID: workspace, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return identity{}, nil, false, nil
	}
	if err != nil {
		return identity{}, nil, false, err
	}
	return identity{Workspace: workspace, Tasks: row.Tasks, Labels: row.Labels, digest: row.Digest}, row.Digest, true, nil
}

// labelled reports whether any agent of the workspace carries the label.
func (m *Master) labelled(ctx context.Context, q *dbsql.Queries, workspace, label string) (bool, error) {
	if !m.managed {
		for _, entry := range m.agents {
			if entry.Workspace == workspace && slices.Contains(entry.Labels, label) {
				return true, nil
			}
		}
		return false, nil
	}
	count, err := q.CountAgentsWithLabel(ctx, dbsql.CountAgentsWithLabelParams{WorkspaceID: workspace, Label: label})
	return count > 0, err
}

func (m *Master) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	name, _ := call.Params["agent"].(string)
	label, _ := call.Params["label"].(string)
	task, _ := call.Params["task"].(string)
	command, _ := call.Params["command"].(string)
	q := dbsql.New(m.pool)
	if err := m.requirePremium(ctx, call.Workspace); errors.Is(err, ErrPremiumRequired) {
		return nil, actionFailure("premium_required")
	} else if err != nil {
		return nil, err
	}
	if command != "" && !protocol.ValidCommand(command) {
		return nil, actionFailure("agent_task_unavailable")
	}
	if label != "" {
		// Any agent with the label that has the task, or allows commands,
		// may claim the job within the usual claim window.
		ok, err := m.labelled(ctx, q, call.Workspace, label)
		if err != nil {
			return nil, err
		}
		if !ok || name != "" {
			return nil, actionFailure("agent_label_unavailable")
		}
		if err := q.EnqueueAgentJob(ctx, dbsql.EnqueueAgentJobParams{
			WorkspaceID: call.Workspace, ExecutionID: uuid(call.ExecutionID), NodeID: text(call.NodeID),
			Label: text(label), Task: text(task), Command: text(command), Approval: approvalOf(call, command),
		}); err != nil {
			return nil, err
		}
		output, _, err := m.Reconcile(ctx, call)
		return output, err
	}
	entry, digest, ok, err := m.lookup(ctx, q, call.Workspace, name)
	if err != nil {
		return nil, err
	}
	if !ok || entry.digest == nil && m.managed || (command == "" && !slices.Contains(entry.Tasks, task)) {
		return nil, actionFailure("agent_task_unavailable")
	}
	if command != "" {
		// Fail early when the host reported that it refuses commands. An
		// agent that has not connected yet gets the usual claim window.
		presence, err := q.AgentCommandPresence(ctx, dbsql.AgentCommandPresenceParams{
			WorkspaceID: call.Workspace, Name: name, Digest: entry.digest,
		})
		if err == nil && !presence.Commands {
			return nil, actionFailure("agent_commands_disabled")
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	err = q.EnqueueAgentJob(ctx, dbsql.EnqueueAgentJobParams{
		WorkspaceID: call.Workspace, ExecutionID: uuid(call.ExecutionID), NodeID: text(call.NodeID), Agent: text(name),
		Task: text(task), Command: text(command), CredentialDigest: digest, Approval: approvalOf(call, command),
	})
	if err != nil {
		return nil, err
	}
	output, _, err := m.Reconcile(ctx, call)
	return output, err
}

// approvalOf returns a command step's stored approval as JSON.
func approvalOf(call workflow.ActionCall, command string) []byte {
	value, ok := call.Params["approval"].(map[string]any)
	if command == "" || !ok {
		return nil
	}
	data, _ := json.Marshal(value)
	return data
}

func uuid(value string) pgtype.UUID {
	var id pgtype.UUID
	_ = id.Scan(value)
	return id
}

func text(value string) pgtype.Text { return pgtype.Text{String: value, Valid: value != ""} }

func (m *Master) Reconcile(ctx context.Context, call workflow.ActionCall) (any, bool, error) {
	job, err := dbsql.New(m.pool).AgentJobOutcome(ctx, dbsql.AgentJobOutcomeParams{ExecutionID: uuid(call.ExecutionID), NodeID: text(call.NodeID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if job.Result.Valid {
		result := map[string]any{"output": job.Output.String}
		if job.Result.Int32 >= 0 {
			result["exitCode"] = int(job.Result.Int32)
		}
		// Failed steps keep the end of the output, so the execution history
		// shows why without opening the Agents page.
		fail := func(code string) error {
			return &workflow.ActionError{Code: code, Permanent: true, Detail: result}
		}
		switch job.Result.Int32 {
		case 0:
			return result, true, nil
		case -1:
			return nil, false, fail("agent_task_timed_out")
		case -2:
			// The agent refused: an unknown task, or a command without consent
			// or without a valid approval. Its output says which.
			return nil, false, fail("agent_task_rejected")
		case -4:
			return nil, false, fail("agent_task_cancelled")
		default:
			return nil, false, fail("agent_task_failed")
		}
	}
	if job.Expired {
		if job.Claimed {
			return nil, false, actionFailure("agent_outcome_unknown")
		}
		return nil, false, actionFailure("agent_offline")
	}
	return nil, false, workflow.ActionPending{Delay: 5 * time.Second}
}

func actionFailure(code string) error { return &workflow.ActionError{Code: code, Permanent: true} }

func (m *Master) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == Prefix+"/enroll" {
		m.enroll(w, r)
		return
	}
	name := r.Header.Get("X-BrightFlow-Agent")
	// Output is at most MaxOutput bytes, which JSON escaping may enlarge. The
	// whole body is read first because a request signature covers it.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8*protocol.MaxOutput))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	credential, ok := m.credential(r, name, body)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	entry := m.agents[name]
	var result protocol.Completion
	if r.URL.Path == Prefix+"/complete" || r.URL.Path == Prefix+"/progress" {
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		var id, lease pgtype.UUID
		if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF ||
			(result.Result == nil) != (r.URL.Path == Prefix+"/progress") ||
			(result.Result != nil && (*result.Result < -4 || *result.Result > 255)) ||
			id.Scan(result.ID) != nil || !id.Valid || lease.Scan(result.Lease) != nil || !lease.Valid ||
			len(result.Output) > protocol.MaxOutput || protocol.CleanOutput([]byte(result.Output)) != result.Output {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}

	ctx := r.Context()
	status := http.StatusNoContent
	var job dbsql.ClaimAgentJobRow
	var cancel bool
	hash := credential.digest
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		var credentialDigest []byte
		if m.managed {
			var authenticated bool
			var err error
			entry, authenticated, err = m.authenticate(ctx, q, name, credential)
			if err != nil {
				return err
			}
			if !authenticated {
				status = http.StatusUnauthorized
				return nil
			}
			credentialDigest = hash
		}
		switch r.URL.Path {
		case Prefix + "/claim", Prefix + "/heartbeat":
			os, arch := platform(r)
			heartbeat := r.URL.Path == Prefix+"/heartbeat"
			commands := r.Header.Get(protocol.CommandsHeader) == "enabled"
			if heartbeat || os == "" {
				if err := q.TouchAgentPresence(ctx, dbsql.TouchAgentPresenceParams{
					WorkspaceID: entry.Workspace, Name: name, Digest: hash, Platform: os, Architecture: arch,
					Commands: commands, Version: protocol.Version(r.Header.Get(protocol.VersionHeader)),
				}); err != nil {
					return err
				}
			}
			if heartbeat {
				return nil
			}
			if err := q.LockAgent(ctx, entry.Workspace+":"+name); err != nil {
				return err
			}
			var err error
			labels := entry.Labels
			if labels == nil {
				labels = []string{}
			}
			job, err = q.ClaimAgentJob(ctx, dbsql.ClaimAgentJobParams{
				Agent: text(name), WorkspaceID: entry.Workspace, Tasks: entry.Tasks, Labels: labels,
				Commands: commands, CredentialDigest: credentialDigest,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err == nil {
				status = http.StatusOK
			}
			return err
		case Prefix + "/complete":
			var lease pgtype.UUID
			_ = lease.Scan(result.Lease)
			count, err := q.CompleteAgentJob(ctx, dbsql.CompleteAgentJobParams{
				ID: result.ID, Lease: lease, Agent: text(name), WorkspaceID: entry.Workspace, Tasks: entry.Tasks,
				CredentialDigest: credentialDigest, Result: pgtype.Int4{Int32: *result.Result, Valid: true},
				Output: pgtype.Text{String: result.Output, Valid: true},
			})
			if count != 1 {
				status = http.StatusConflict
			}
			return err
		case Prefix + "/progress":
			var lease pgtype.UUID
			_ = lease.Scan(result.Lease)
			var err error
			cancel, err = q.ReportAgentProgress(ctx, dbsql.ReportAgentProgressParams{
				ID: result.ID, Lease: lease, Agent: text(name), WorkspaceID: entry.Workspace,
				CredentialDigest: credentialDigest, Output: result.Output,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				status = http.StatusConflict
				return nil
			}
			status = http.StatusOK
			return err
		default:
			status = http.StatusNotFound
			return nil
		}
	})
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == Prefix+"/progress" {
		_ = json.NewEncoder(w).Encode(protocol.Progress{Cancel: cancel})
		return
	}
	_ = json.NewEncoder(w).Encode(protocol.Assignment{ID: job.ID, Task: job.Task.String, Command: job.Command.String, Lease: job.Lease.String(), Approval: job.Approval, Label: job.Label.String})
}

// enroll exchanges a one-time enrollment code for the agent's credential. The
// install scripts call it after verifying the downloaded binary.
func (m *Master) enroll(w http.ResponseWriter, r *http.Request) {
	name := r.Header.Get("X-BrightFlow-Agent")
	code, hasCode := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !m.managed || !protocol.ValidName(name) || !hasCode || len(code) != 64 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var in struct {
		PublicKey string `json:"publicKey"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	var public []byte
	var err error
	if decoder.Decode(&in) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if public, err = base64.StdEncoding.DecodeString(in.PublicKey); err != nil || len(public) != ed25519.PublicKeySize {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	codeHash := sha256.Sum256([]byte(code))
	digest := sha256.Sum256(public)
	ctx := r.Context()
	enrolled := false
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		workspace, err := q.EnrollAgent(ctx, dbsql.EnrollAgentParams{Digest: digest[:], PublicKey: public, EnrollmentDigest: codeHash[:], Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		enrolled = true
		// The previous credential, if any, stopped working.
		return q.DeleteAgentPresence(ctx, dbsql.DeleteAgentPresenceParams{WorkspaceID: workspace, Name: name})
	})
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if !enrolled {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"keyId": hex.EncodeToString(digest[:])})
}

// credentials is what a request presents: a signature made with the agent's
// enrolled Ed25519 key, or a bearer token (static registries and connection
// files). digest is the key ID or the token's hash.
type credentials struct {
	digest    []byte
	signature *protocol.Signature
	method    string
	path      string
	body      []byte
}

// credential reads a request's credentials and, for static registries,
// checks them. Managed credentials are checked by authenticate.
func (m *Master) credential(r *http.Request, name string, body []byte) (credentials, bool) {
	if !protocol.ValidName(name) {
		return credentials{}, false
	}
	header := r.Header.Get("Authorization")
	if signature, ok := protocol.ParseSignature(header); ok {
		digest, _ := hex.DecodeString(signature.KeyID)
		return credentials{digest: digest, signature: &signature, method: r.Method, path: r.URL.Path, body: body}, m.managed
	}
	token, hasToken := strings.CutPrefix(header, "Bearer ")
	if !hasToken || len(token) != 64 {
		return credentials{}, false
	}
	hash := sha256.Sum256([]byte(token))
	if !m.managed {
		entry, ok := m.agents[name]
		return credentials{digest: hash[:]}, ok && subtle.ConstantTimeCompare(hash[:], entry.digest) == 1
	}
	return credentials{digest: hash[:]}, true
}

// authenticate checks managed credentials: a signature must verify with the
// enrolled key and use a fresh nonce; a token must match a registration that
// has no enrolled key.
func (m *Master) authenticate(ctx context.Context, q *dbsql.Queries, name string, c credentials) (identity, bool, error) {
	row, err := q.AuthenticateAgent(ctx, dbsql.AuthenticateAgentParams{Digest: c.digest, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return identity{}, false, nil
	}
	if err != nil {
		return identity{}, false, err
	}
	if c.signature == nil {
		if row.PublicKey != nil {
			return identity{}, false, nil
		}
	} else {
		now := time.Now()
		if row.PublicKey == nil || !c.signature.Verify(row.PublicKey, c.method, c.path, name, c.body, now) {
			return identity{}, false, nil
		}
		if c.signature.Nonce[0] == 0 {
			// Prune now and then; expired nonces are useless to an attacker.
			if err := q.PruneAgentNonces(ctx); err != nil {
				return identity{}, false, err
			}
		}
		fresh, err := q.UseAgentNonce(ctx, dbsql.UseAgentNonceParams{
			Digest: c.digest, Nonce: c.signature.Nonce,
			ExpiresAt: pgtype.Timestamptz{Time: c.signature.Timestamp.Add(protocol.SignatureWindow), Valid: true},
		})
		if err != nil || fresh != 1 {
			return identity{}, false, err
		}
	}
	return identity{Workspace: row.WorkspaceID, Tasks: row.Tasks, Labels: row.Labels}, true, nil
}

// Authorized reports whether a request carries valid agent credentials or an
// unused enrollment code. The install scripts use it to download the agent
// binary, before they exchange the code.
func (m *Master) Authorized(r *http.Request) (bool, error) {
	name := r.Header.Get("X-BrightFlow-Agent")
	c, ok := m.credential(r, name, nil)
	if !ok || !m.managed {
		return ok, nil
	}
	var authorized bool
	err := pgx.BeginFunc(r.Context(), m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		var err error
		if _, authorized, err = m.authenticate(r.Context(), q, name, c); err != nil || authorized || c.signature != nil {
			return err
		}
		_, err = q.EnrollmentPending(r.Context(), dbsql.EnrollmentPendingParams{EnrollmentDigest: c.digest, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		authorized = err == nil
		return err
	})
	return authorized, err
}

func platform(r *http.Request) (string, string) {
	os, arch := r.Header.Get("X-BrightFlow-Agent-OS"), r.Header.Get("X-BrightFlow-Agent-Arch")
	if !slices.Contains([]string{"windows", "linux", "darwin"}, os) {
		return "", ""
	}
	if arch != "amd64" && arch != "arm64" {
		return os, ""
	}
	return os, arch
}
