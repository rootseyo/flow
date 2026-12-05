package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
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
	digest    []byte
}

type Master struct {
	pool    *pgxpool.Pool
	agents  map[string]identity
	managed bool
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
		for _, task := range entry.Tasks {
			if !protocol.ValidName(task) {
				return nil, errors.New("invalid agent task name")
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
		// A step runs either a task named in the agent's local configuration
		// or, on hosts that allow it, a fixed shell command.
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["agent"],"properties":{` +
			`"agent":{"type":"string","pattern":"` + protocol.NamePattern + `"},` +
			`"task":{"type":"string","pattern":"` + protocol.NamePattern + `"},` +
			`"command":{"type":"string","minLength":1,"maxLength":` + strconv.Itoa(protocol.MaxCommand) + `}}}`),
		Validate: func(config map[string]any) error {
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
		Action: m,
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
	return identity{Workspace: workspace, Tasks: row.Tasks, digest: row.Digest}, row.Digest, true, nil
}

func (m *Master) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	name, _ := call.Params["agent"].(string)
	task, _ := call.Params["task"].(string)
	command, _ := call.Params["command"].(string)
	q := dbsql.New(m.pool)
	entry, digest, ok, err := m.lookup(ctx, q, call.Workspace, name)
	if err != nil {
		return nil, err
	}
	if !ok || (command == "" && !slices.Contains(entry.Tasks, task)) || (command != "" && !protocol.ValidCommand(command)) {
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
		WorkspaceID: call.Workspace, ExecutionID: uuid(call.ExecutionID), NodeID: text(call.NodeID), Agent: name,
		Task: text(task), Command: text(command), CredentialDigest: digest,
	})
	if err != nil {
		return nil, err
	}
	output, _, err := m.Reconcile(ctx, call)
	return output, err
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
		switch job.Result.Int32 {
		case 0:
			return map[string]any{"exitCode": 0, "output": job.Output.String}, true, nil
		case -1:
			return nil, false, actionFailure("agent_task_timed_out")
		case -2:
			return nil, false, actionFailure("agent_task_unavailable")
		default:
			return nil, false, actionFailure("agent_task_failed")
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
	name := r.Header.Get("X-BrightFlow-Agent")
	token, hasToken := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !protocol.ValidName(name) || !hasToken || len(token) != 64 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	hash := sha256.Sum256([]byte(token))
	entry, ok := m.agents[name]
	if !m.managed && (!ok || subtle.ConstantTimeCompare(hash[:], entry.digest) != 1) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var result protocol.Completion
	if r.URL.Path == Prefix+"/complete" {
		// Output is at most MaxOutput bytes, which JSON escaping may enlarge.
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*protocol.MaxOutput))
		decoder.DisallowUnknownFields()
		var id, lease pgtype.UUID
		if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF ||
			result.Result == nil || *result.Result < -3 || *result.Result > 255 ||
			id.Scan(result.ID) != nil || !id.Valid || lease.Scan(result.Lease) != nil || !lease.Valid ||
			len(result.Output) > protocol.MaxOutput || protocol.CleanOutput([]byte(result.Output)) != result.Output {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}

	ctx := r.Context()
	status := http.StatusNoContent
	var job dbsql.ClaimAgentJobRow
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		var credentialDigest []byte
		if m.managed {
			row, err := q.AuthenticateAgent(ctx, dbsql.AuthenticateAgentParams{Digest: hash[:], Name: name})
			if errors.Is(err, pgx.ErrNoRows) {
				status = http.StatusUnauthorized
				return nil
			}
			if err != nil {
				return err
			}
			entry = identity{Workspace: row.WorkspaceID, Tasks: row.Tasks}
			credentialDigest = hash[:]
		}
		switch r.URL.Path {
		case Prefix + "/claim", Prefix + "/heartbeat":
			os, arch := platform(r)
			heartbeat := r.URL.Path == Prefix+"/heartbeat"
			commands := r.Header.Get(protocol.CommandsHeader) == "enabled"
			if heartbeat || os == "" {
				if err := q.TouchAgentPresence(ctx, dbsql.TouchAgentPresenceParams{
					WorkspaceID: entry.Workspace, Name: name, Digest: hash[:], Platform: os, Architecture: arch,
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
			job, err = q.ClaimAgentJob(ctx, dbsql.ClaimAgentJobParams{
				Agent: name, WorkspaceID: entry.Workspace, Tasks: entry.Tasks, Commands: commands, CredentialDigest: credentialDigest,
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
				ID: result.ID, Lease: lease, Agent: name, WorkspaceID: entry.Workspace, Tasks: entry.Tasks,
				CredentialDigest: credentialDigest, Result: pgtype.Int4{Int32: *result.Result, Valid: true},
				Output: pgtype.Text{String: result.Output, Valid: true},
			})
			if count != 1 {
				status = http.StatusConflict
			}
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
	_ = json.NewEncoder(w).Encode(protocol.Assignment{ID: job.ID, Task: job.Task.String, Command: job.Command.String, Lease: job.Lease.String()})
}

// Authorized reports whether a request carries valid agent credentials. The
// install scripts use it to download the agent binary.
func (m *Master) Authorized(r *http.Request) (bool, error) {
	name := r.Header.Get("X-BrightFlow-Agent")
	token, hasToken := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !protocol.ValidName(name) || !hasToken || len(token) != 64 {
		return false, nil
	}
	hash := sha256.Sum256([]byte(token))
	if !m.managed {
		entry, ok := m.agents[name]
		return ok && subtle.ConstantTimeCompare(hash[:], entry.digest) == 1, nil
	}
	_, err := dbsql.New(m.pool).AuthenticateAgent(r.Context(), dbsql.AuthenticateAgentParams{Digest: hash[:], Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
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
