// Package aiagent manages a workspace's AI agents: a provider API key stored
// encrypted, a model and an optional system prompt (ADR 0028). Test runs from
// the Agents page and ai.prompt workflow steps call the provider through this
// service, which records every call with its token usage and response.
package aiagent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BrightNetworks-kr/B-Flow/connectors/ai"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Errors returned to the API; their text is the API error code.
var (
	ErrInvalid  = errors.New("invalid_ai_agent")
	ErrConflict = errors.New("ai_agent_name_taken")
	ErrNotFound = errors.New("ai_agent_not_found")
	ErrLimit    = errors.New("ai_agent_limit_reached")
)

// MaxAgents per workspace.
const MaxAgents = 20

// Stored prompt and response text per call.
const maxStored = 16 << 10

var namePattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,62}$`)

// Service is safe for concurrent use.
type Service struct {
	pool   *pgxpool.Pool
	cipher *credential.Cipher
	client *ai.Client
}

// New needs the credential key; without it AI agents are unavailable.
func New(pool *pgxpool.Pool, cipher *credential.Cipher, client *ai.Client) *Service {
	return &Service{pool: pool, cipher: cipher, client: client}
}

// Agent is an AI agent without its key.
type Agent struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Provider     string     `json:"provider"`
	Model        string     `json:"model"`
	SystemPrompt string     `json:"systemPrompt"`
	KeyHint      string     `json:"keyHint"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	LastTestAt   *time.Time `json:"lastTestAt,omitempty"`
	LastTestOK   *bool      `json:"lastTestOk,omitempty"`
	LastError    string     `json:"lastError,omitempty"`
	Usage        Usage      `json:"usage"`
}

// Usage is the last 30 days of calls.
type Usage struct {
	Calls        int64      `json:"calls"`
	Failures     int64      `json:"failures"`
	InputTokens  int64      `json:"inputTokens"`
	OutputTokens int64      `json:"outputTokens"`
	LastCallAt   *time.Time `json:"lastCallAt,omitempty"`
}

// Input creates or changes an agent. An empty key keeps the stored one.
type Input struct {
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	SystemPrompt string `json:"systemPrompt"`
	APIKey       string `json:"apiKey"`
}

// Call is one recorded request.
type Call struct {
	ID           int64     `json:"id"`
	Source       string    `json:"source"`
	ExecutionID  string    `json:"executionId,omitempty"`
	NodeID       string    `json:"nodeId,omitempty"`
	Model        string    `json:"model"`
	Prompt       string    `json:"prompt"`
	Response     string    `json:"response"`
	InputTokens  int32     `json:"inputTokens"`
	OutputTokens int32     `json:"outputTokens"`
	DurationMs   int32     `json:"durationMs"`
	Status       string    `json:"status"`
	ErrorCode    string    `json:"errorCode,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Day is one day of usage.
type Day struct {
	Day          string `json:"day"`
	Calls        int64  `json:"calls"`
	InputTokens  int64  `json:"inputTokens"`
	OutputTokens int64  `json:"outputTokens"`
}

func timePtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// List returns the workspace's agents with their usage.
func (s *Service) List(ctx context.Context, workspace string) ([]Agent, error) {
	rows, err := dbsql.New(s.pool).ListAIAgents(ctx, workspace)
	if err != nil {
		return nil, err
	}
	items := make([]Agent, 0, len(rows))
	for _, r := range rows {
		a := Agent{
			ID: r.ID, Name: r.Name, Provider: r.Provider, Model: r.Model, SystemPrompt: r.SystemPrompt,
			KeyHint: r.KeyHint, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time,
			LastTestAt: timePtr(r.LastTestAt), LastError: r.LastError.String,
			Usage: Usage{Calls: r.Calls, Failures: r.Failures, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, LastCallAt: timePtr(r.LastCallAt)},
		}
		if r.LastTestOk.Valid {
			ok := r.LastTestOk.Bool
			a.LastTestOK = &ok
		}
		items = append(items, a)
	}
	return items, nil
}

func (in *Input) normalize(create bool) error {
	in.Name = strings.TrimSpace(in.Name)
	in.APIKey = strings.TrimSpace(in.APIKey)
	model, ok := ai.ValidModel(in.Model)
	in.Model = model
	switch {
	case !namePattern.MatchString(in.Name), !ok, !ai.ValidProvider(in.Provider),
		utf8.RuneCountInString(in.SystemPrompt) > ai.MaxSystem, !utf8.ValidString(in.SystemPrompt),
		strings.ContainsRune(in.SystemPrompt, 0):
		return ErrInvalid
	case create && in.APIKey == "", in.APIKey != "" && !ai.ValidKey(in.APIKey):
		return ErrInvalid
	}
	return nil
}

func audit(ctx context.Context, q *dbsql.Queries, workspace, actor, action string, detail map[string]any) error {
	data, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.AuditAgent(ctx, dbsql.AuditAgentParams{WorkspaceID: workspace, ActorID: uuid(actor), Action: action, Detail: data})
}

func uuid(value string) pgtype.UUID {
	var id pgtype.UUID
	_ = id.Scan(value)
	return id
}

func unique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "ai_agents_workspace_id_name_key")
}

// Create stores a new agent and returns its ID.
func (s *Service) Create(ctx context.Context, workspace, actor string, in Input) (string, error) {
	if err := in.normalize(true); err != nil {
		return "", err
	}
	id := credential.NewID()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := dbsql.New(tx)
	if _, err := q.LockWorkspaceForLimits(ctx, workspace); err != nil {
		return "", err
	}
	if count, err := q.CountAIAgents(ctx, workspace); err != nil {
		return "", err
	} else if count >= MaxAgents {
		return "", ErrLimit
	}
	err = q.CreateAIAgent(ctx, dbsql.CreateAIAgentParams{
		ID: id, WorkspaceID: workspace, Name: in.Name, Provider: in.Provider, Model: in.Model, SystemPrompt: in.SystemPrompt,
		KeyCiphertext: s.cipher.Seal(workspace, id, in.APIKey), KeyVersion: credential.Version, KeyHint: ai.Hint(in.APIKey),
		CreatedBy: uuid(actor),
	})
	if unique(err) {
		return "", ErrConflict
	}
	if err != nil {
		return "", err
	}
	if err := audit(ctx, q, workspace, actor, "ai_agent.create", map[string]any{"id": id, "name": in.Name, "provider": in.Provider, "model": in.Model}); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// Update changes an agent; the provider is fixed once created.
func (s *Service) Update(ctx context.Context, workspace, actor, id string, in Input) error {
	q := dbsql.New(s.pool)
	row, err := q.GetAIAgent(ctx, dbsql.GetAIAgentParams{WorkspaceID: workspace, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	in.Provider = row.Provider
	if err := in.normalize(false); err != nil {
		return err
	}
	params := dbsql.UpdateAIAgentParams{WorkspaceID: workspace, ID: id, Name: in.Name, Model: in.Model, SystemPrompt: in.SystemPrompt}
	if in.APIKey != "" {
		params.KeyCiphertext = s.cipher.Seal(workspace, id, in.APIKey)
		params.KeyVersion = pgtype.Int4{Int32: credential.Version, Valid: true}
		params.KeyHint = pgtype.Text{String: ai.Hint(in.APIKey), Valid: true}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q = dbsql.New(tx)
	n, err := q.UpdateAIAgent(ctx, params)
	if unique(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if err := audit(ctx, q, workspace, actor, "ai_agent.update", map[string]any{"id": id, "name": in.Name, "model": in.Model, "keyChanged": in.APIKey != ""}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Delete removes an agent and its call history.
func (s *Service) Delete(ctx context.Context, workspace, actor, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := dbsql.New(tx)
	n, err := q.DeleteAIAgent(ctx, dbsql.DeleteAIAgentParams{WorkspaceID: workspace, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if err := audit(ctx, q, workspace, actor, "ai_agent.delete", map[string]any{"id": id}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type resolved struct {
	row dbsql.AiAgent
	key string
}

func (s *Service) resolve(ctx context.Context, workspace, id string) (resolved, error) {
	row, err := dbsql.New(s.pool).GetAIAgent(ctx, dbsql.GetAIAgentParams{WorkspaceID: workspace, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return resolved{}, ErrNotFound
	}
	if err != nil {
		return resolved{}, err
	}
	key, err := s.cipher.Open(workspace, id, row.KeyVersion, row.KeyCiphertext)
	if err != nil {
		return resolved{}, err
	}
	return resolved{row: row, key: key}, nil
}

// Models lists the models the stored key can use. A provider and key given
// before the agent is saved are used instead.
func (s *Service) Models(ctx context.Context, workspace, id, provider, key string) ([]string, error) {
	if id != "" {
		r, err := s.resolve(ctx, workspace, id)
		if err != nil {
			return nil, err
		}
		provider = r.row.Provider
		if key == "" {
			key = r.key
		}
	}
	if !ai.ValidProvider(provider) || !ai.ValidKey(key) {
		return nil, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.client.Models(ctx, provider, key)
}

// Prompt is one request to an agent.
type Prompt struct {
	Prompt      string
	System      string
	Model       string
	MaxTokens   int
	Timeout     time.Duration
	Source      string
	ExecutionID string
	NodeID      string
}

// Result is a completed call.
type Result struct {
	ai.Response
	CallID     int64  `json:"callId"`
	Agent      string `json:"agent"`
	Provider   string `json:"provider"`
	DurationMs int64  `json:"durationMs"`
}

// clean removes NUL characters, which neither PostgreSQL text nor workflow
// values can hold.
func clean(text string) string { return strings.ReplaceAll(text, "\x00", "") }

func clip(text string) string {
	text = clean(text)
	if len(text) <= maxStored {
		return text
	}
	cut := maxStored
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "\n…"
}

// Run sends a prompt with the agent's key, model and system prompt (unless
// the step overrides them) and records the call.
func (s *Service) Run(ctx context.Context, workspace, id string, p Prompt) (Result, error) {
	r, err := s.resolve(ctx, workspace, id)
	if err != nil {
		return Result{}, err
	}
	model := r.row.Model
	if p.Model != "" {
		model = p.Model
	}
	system := r.row.SystemPrompt
	if p.System != "" {
		system = p.System
	}
	timeout := p.Timeout
	if timeout <= 0 || timeout > ai.DefaultTimeout {
		timeout = ai.DefaultTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	started := time.Now()
	response, callErr := s.client.Complete(callCtx, r.row.Provider, r.key, ai.Request{Model: model, System: system, Prompt: p.Prompt, MaxTokens: p.MaxTokens})
	cancel()
	elapsed := time.Since(started)
	response.Text, response.Model, response.StopReason = clean(response.Text), clean(response.Model), clean(response.StopReason)
	status, code := "succeeded", pgtype.Text{}
	if callErr != nil {
		status = "failed"
		code = pgtype.Text{String: errorCode(callErr), Valid: true}
	}
	q := dbsql.New(s.pool)
	params := dbsql.InsertAIAgentCallParams{
		WorkspaceID: workspace, AiAgentID: id, Source: p.Source, Model: or(response.Model, model),
		Prompt: clip(p.Prompt), Response: clip(response.Text),
		InputTokens: int32(response.InputTokens), OutputTokens: int32(response.OutputTokens),
		DurationMs: int32(elapsed.Milliseconds()), Status: status, ErrorCode: code,
	}
	if p.ExecutionID != "" {
		params.ExecutionID = uuid(p.ExecutionID)
		params.NodeID = pgtype.Text{String: p.NodeID, Valid: p.NodeID != ""}
	}
	// The call already happened; record it even if the caller gave up.
	recordCtx, cancelRecord := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelRecord()
	row, err := q.InsertAIAgentCall(recordCtx, params)
	if err != nil {
		// Failing here would make the workflow send, and the customer pay for,
		// the same prompt again. The answer is worth more than its record.
		slog.Error("AI agent call not recorded", "agent", id, "source", p.Source, "error", err)
	}
	if p.Source == "test" {
		_ = q.RecordAIAgentTest(recordCtx, dbsql.RecordAIAgentTestParams{
			WorkspaceID: workspace, ID: id, LastTestOk: pgtype.Bool{Bool: callErr == nil, Valid: true}, LastError: code,
		})
	}
	if callErr != nil {
		return Result{}, callErr
	}
	return Result{Response: response, CallID: row.ID, Agent: r.row.Name, Provider: r.row.Provider, DurationMs: elapsed.Milliseconds()}, nil
}

func or(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func errorCode(err error) string {
	var e *ai.Error
	if errors.As(err, &e) {
		return e.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "ai_timeout"
	}
	return "ai_call_failed"
}

// Calls returns recorded calls, newest first.
func (s *Service) Calls(ctx context.Context, workspace, id string, before int64, limit int) ([]Call, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	q := dbsql.New(s.pool)
	if _, err := q.GetAIAgent(ctx, dbsql.GetAIAgentParams{WorkspaceID: workspace, ID: id}); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	rows, err := q.ListAIAgentCalls(ctx, dbsql.ListAIAgentCallsParams{
		WorkspaceID: workspace, AiAgentID: id, Limit: int32(limit), Before: pgtype.Int8{Int64: before, Valid: before > 0},
	})
	if err != nil {
		return nil, err
	}
	calls := make([]Call, 0, len(rows))
	for _, r := range rows {
		c := Call{
			ID: r.ID, Source: r.Source, NodeID: r.NodeID.String, Model: r.Model, Prompt: r.Prompt, Response: r.Response,
			InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, DurationMs: r.DurationMs, Status: r.Status,
			ErrorCode: r.ErrorCode.String, CreatedAt: r.CreatedAt.Time,
		}
		if r.ExecutionID.Valid {
			c.ExecutionID = r.ExecutionID.String()
		}
		calls = append(calls, c)
	}
	return calls, nil
}

// Daily returns calls and tokens per day for the last 30 days.
func (s *Service) Daily(ctx context.Context, workspace, id string) ([]Day, error) {
	rows, err := dbsql.New(s.pool).AIAgentDailyUsage(ctx, dbsql.AIAgentDailyUsageParams{WorkspaceID: workspace, AiAgentID: id})
	if err != nil {
		return nil, err
	}
	days := make([]Day, 0, len(rows))
	for _, r := range rows {
		days = append(days, Day{Day: r.Day.Time.Format("2006-01-02"), Calls: r.Calls, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens})
	}
	return days, nil
}

// Options lists agents for the workflow editor: ID, name, provider and model only.
func (s *Service) Options(ctx context.Context, workspace string) ([]Agent, error) {
	items, err := s.List(ctx, workspace)
	for i := range items {
		items[i].SystemPrompt, items[i].KeyHint, items[i].LastError = "", "", ""
		items[i].Usage = Usage{}
	}
	return items, err
}
