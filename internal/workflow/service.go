package workflow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

const (
	queued    = "queued"
	running   = "running"
	succeeded = "succeeded"
	failed    = "failed"
	skipped   = "skipped"
)

var ErrVersionConflict = errors.New("workflow version conflicts")

// ErrAdministratorRequired means the definition contains a step that only a
// workspace administrator may publish.
var ErrAdministratorRequired = errors.New("workflow requires an administrator")

// ErrProtected means the latest version contains a protected step such as an
// approval, so only a workspace administrator may replace or go around it.
var ErrProtected = errors.New("workflow is protected by an approval step")

// ErrReserved means the workspace lets only administrators publish workflows
// with steps such as agent tasks, and no administrator published this one.
var ErrReserved = errors.New("workspace reserves this workflow to administrators")

// ErrAccountable means the workflow has runs with approvals or steps such as
// agent tasks, whose records only an administrator may delete with it.
var ErrAccountable = errors.New("workflow has records that only an administrator may delete")

type Service struct {
	pool   *pgxpool.Pool
	client *river.Client[pgx.Tx]
	// Limits caps manual executions per month (ADR 0017).
	Limits quota.Limits
}

func New(pool *pgxpool.Pool, client *river.Client[pgx.Tx]) *Service {
	return &Service{pool: pool, client: client}
}

type LastExecution struct {
	ID         string    `json:"id"`
	Status     string    `json:"status"`
	WaitingFor string    `json:"waitingFor,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

type Workflow struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	LatestVersion int32          `json:"latestVersion"`
	CreatedAt     time.Time      `json:"createdAt"`
	Active        bool           `json:"active,omitempty"`
	ActiveVersion int32          `json:"activeVersion,omitempty"`
	TriggerKind   string         `json:"triggerKind,omitempty"`
	LastExecution *LastExecution `json:"lastExecution,omitempty"`
	// NextRunAt is the next run of an active schedule trigger.
	NextRunAt *time.Time `json:"nextRunAt,omitempty"`
	// Runs24h and Failed24h count executions started in the last 24 hours.
	Runs24h   int32 `json:"runs24h"`
	Failed24h int32 `json:"failed24h"`
	// StartType is the trigger node type of the active version, or of the
	// latest version when inactive; Schedule is set for schedule triggers.
	StartType string         `json:"startType,omitempty"`
	Schedule  *ScheduleBrief `json:"schedule,omitempty"`
}

type ScheduleBrief struct {
	Cron     string `json:"cron"`
	TimeZone string `json:"timeZone"`
}

type WorkflowPage struct {
	Items []Workflow `json:"items"`
	Next  string     `json:"next,omitempty"`
}

type Version struct {
	WorkflowID string          `json:"workflowId"`
	Version    int32           `json:"version"`
	Definition json.RawMessage `json:"definition"`
	Layout     json.RawMessage `json:"layout"`
	CreatedAt  time.Time       `json:"createdAt"`
}

// PublishInput publishes a definition. When DraftRevision is set, the shared
// draft must still have that revision (0 means no draft) and is removed.
type PublishInput struct {
	BaseVersion   int32           `json:"baseVersion"`
	Definition    json.RawMessage `json:"definition"`
	Layout        json.RawMessage `json:"layout"`
	DraftRevision *int64          `json:"draftRevision"`
}

type Execution struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflowId"`
	Version    int32  `json:"version"`
	Status     string `json:"status"`
	// WaitingFor is "approval" while a running execution waits for a person.
	WaitingFor string          `json:"waitingFor,omitempty"`
	Input      json.RawMessage `json:"input"`
	ErrorCode  string          `json:"errorCode,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
	StartedAt  *time.Time      `json:"startedAt,omitempty"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
	Nodes      []NodeExecution `json:"nodes"`
}

type NodeExecution struct {
	NodeID     string          `json:"nodeId"`
	Position   int32           `json:"position"`
	Status     string          `json:"status"`
	Output     json.RawMessage `json:"output,omitempty"`
	Branch     string          `json:"branch,omitempty"`
	ErrorCode  string          `json:"errorCode,omitempty"`
	StartedAt  *time.Time      `json:"startedAt,omitempty"`
	FinishedAt time.Time       `json:"finishedAt"`
}

func workflowEntity(row dbsql.Workflow) Workflow {
	return Workflow{ID: row.ID, Name: row.Name, LatestVersion: row.LatestVersion, CreatedAt: row.CreatedAt.Time}
}

func versionEntity(row dbsql.WorkflowVersion) Version {
	return Version{WorkflowID: row.WorkflowID, Version: row.Version, Definition: row.Definition, Layout: row.Layout, CreatedAt: row.CreatedAt.Time}
}

func executionEntity(row dbsql.WorkflowExecution, records []dbsql.WorkflowNodeExecution) Execution {
	result := Execution{
		ID: row.ID, WorkflowID: row.WorkflowID, Version: row.Version, Input: row.Input, Status: row.Status,
		ErrorCode: row.ErrorCode, CreatedAt: row.CreatedAt.Time, StartedAt: timePointer(row.StartedAt),
		FinishedAt: timePointer(row.FinishedAt), Nodes: make([]NodeExecution, 0, len(records)),
	}
	for _, record := range records {
		result.Nodes = append(result.Nodes, NodeExecution{
			NodeID: record.NodeID, Position: record.Position, Status: record.Status, Output: record.Output,
			Branch: record.Branch, ErrorCode: record.ErrorCode, StartedAt: timePointer(record.StartedAt),
			FinishedAt: record.FinishedAt.Time,
		})
	}
	return result
}

func timePointer(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	return &value.Time
}

type workflowCursor struct {
	N string `json:"n"`
	I string `json:"i"`
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func validateWorkflowName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 120 || name == "" || strings.ContainsRune(name, 0) {
		return "", ValidationError("workflow name must contain 1–120 characters")
	}
	return name, nil
}

func (s *Service) List(ctx context.Context, workspace, q, cursor string) (WorkflowPage, error) {
	params := dbsql.ListWorkflowsParams{WorkspaceID: workspace}
	if q = strings.TrimSpace(q); q != "" {
		if !utf8.ValidString(q) || utf8.RuneCountInString(q) > 120 {
			return WorkflowPage{}, ValidationError("search query must contain at most 120 characters")
		}
		params.Q = pgtype.Text{String: likeEscaper.Replace(q), Valid: true}
	}
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			return WorkflowPage{}, ValidationError("invalid_cursor")
		}
		var c workflowCursor
		if err := json.Unmarshal(raw, &c); err != nil {
			return WorkflowPage{}, ValidationError("invalid_cursor")
		}
		var afterID pgtype.UUID
		if err := afterID.Scan(c.I); err != nil || !afterID.Valid {
			return WorkflowPage{}, ValidationError("invalid_cursor")
		}
		params.AfterName = pgtype.Text{String: c.N, Valid: true}
		params.AfterID = afterID
	}
	rows, err := dbsql.New(s.pool).ListWorkflows(ctx, params)
	if err != nil {
		return WorkflowPage{}, err
	}
	result := WorkflowPage{Items: make([]Workflow, 0, min(len(rows), 50))}
	for _, row := range rows[:min(len(rows), 50)] {
		w := Workflow{
			ID:            row.ID,
			Name:          row.Name,
			LatestVersion: row.LatestVersion,
			CreatedAt:     row.CreatedAt.Time,
		}
		if row.ActiveVersion > 0 {
			w.Active = true
			w.ActiveVersion = row.ActiveVersion
			w.TriggerKind = row.TriggerKind
		}
		w.Runs24h, w.Failed24h = row.Runs24h, row.Failed24h
		w.StartType = row.StartType
		if row.StartType == "core.schedule" && row.StartCron != "" {
			w.Schedule = &ScheduleBrief{Cron: row.StartCron, TimeZone: row.StartTimeZone}
		}
		if w.Active && row.NextRunAt.Valid {
			w.NextRunAt = &row.NextRunAt.Time
		}
		if row.LastExecutionID != "" && row.LastExecutionAt.Valid {
			w.LastExecution = &LastExecution{
				ID:         row.LastExecutionID,
				Status:     row.LastExecutionStatus,
				WaitingFor: waitingFor(row.LastExecutionWaiting),
				CreatedAt:  row.LastExecutionAt.Time,
			}
		}
		result.Items = append(result.Items, w)
	}
	if len(rows) > 50 {
		last := rows[49]
		encoded, err := json.Marshal(workflowCursor{N: strings.ToLower(last.Name), I: last.ID})
		if err != nil {
			return WorkflowPage{}, err
		}
		result.Next = base64.RawURLEncoding.EncodeToString(encoded)
	}
	return result, nil
}

func (s *Service) Get(ctx context.Context, workspace, id string) (Workflow, error) {
	row, err := dbsql.New(s.pool).GetWorkflow(ctx, dbsql.GetWorkflowParams{WorkspaceID: workspace, ID: id})
	return workflowEntity(row), err
}

func (s *Service) GetVersion(ctx context.Context, workspace, id string, version int32) (Version, error) {
	row, err := dbsql.New(s.pool).GetWorkflowVersion(ctx, dbsql.GetWorkflowVersionParams{WorkspaceID: workspace, WorkflowID: id, Version: version})
	return versionEntity(row), err
}

func (s *Service) Create(ctx context.Context, actor auth.Identity, name string, document, layout json.RawMessage) (Workflow, error) {
	name, err := validateWorkflowName(name)
	if err != nil {
		return Workflow{}, err
	}
	if err := Validate(document); err != nil {
		return Workflow{}, err
	}
	layout, err = normalizeLayout(layout)
	if err != nil {
		return Workflow{}, err
	}
	var row dbsql.Workflow
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		var err error
		row, err = q.CreateWorkflow(ctx, dbsql.CreateWorkflowParams{WorkspaceID: actor.WorkspaceID, Name: name})
		if err != nil {
			return err
		}
		_, err = publish(ctx, q, actor, row.ID, row.LatestVersion, document, layout)
		return err
	})
	return workflowEntity(row), err
}

func (s *Service) Rename(ctx context.Context, actor auth.Identity, id, name string) (Workflow, error) {
	var err error
	name, err = validateWorkflowName(name)
	if err != nil {
		return Workflow{}, err
	}
	var row dbsql.Workflow
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		var err error
		row, err = q.RenameWorkflow(ctx, dbsql.RenameWorkflowParams{
			WorkspaceID: actor.WorkspaceID,
			ID:          id,
			Name:        name,
		})
		if err != nil {
			return err
		}
		return audit(ctx, q, actor, id, "workflow.renamed")
	})
	return workflowEntity(row), err
}

func (s *Service) Publish(ctx context.Context, actor auth.Identity, id string, input PublishInput) (Version, error) {
	baseVersion := input.BaseVersion
	if baseVersion < 1 {
		return Version{}, ValidationError("baseVersion must be positive")
	}
	if err := Validate(input.Definition); err != nil {
		return Version{}, err
	}
	layout, err := normalizeLayout(input.Layout)
	if err != nil {
		return Version{}, err
	}
	var row dbsql.WorkflowVersion
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		latest, err := q.AdvanceWorkflowVersion(ctx, dbsql.AdvanceWorkflowVersionParams{
			WorkspaceID: actor.WorkspaceID, ID: id, BaseVersion: baseVersion,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			if _, err := q.GetWorkflow(ctx, dbsql.GetWorkflowParams{WorkspaceID: actor.WorkspaceID, ID: id}); err != nil {
				return err
			}
			return ErrVersionConflict
		}
		if err != nil {
			return err
		}
		if input.DraftRevision != nil && *input.DraftRevision > 0 {
			deleted, err := q.DeleteWorkflowDraft(ctx, dbsql.DeleteWorkflowDraftParams{
				WorkspaceID: actor.WorkspaceID, WorkflowID: id, ExpectedRevision: *input.DraftRevision,
			})
			if err != nil {
				return err
			}
			if deleted == 0 {
				return ErrDraftConflict
			}
		} else if input.DraftRevision != nil {
			if _, err := q.GetWorkflowDraft(ctx, dbsql.GetWorkflowDraftParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id}); err == nil {
				return ErrDraftConflict
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		// The row is locked and baseVersion was the latest version. Any change can
		// alter what is approved (other steps, their order, the request's text), so
		// comparing only the approval step would not be enough.
		if err := checkProtected(ctx, q, actor, id, baseVersion); err != nil {
			return err
		}
		row, err = publish(ctx, q, actor, id, latest, input.Definition, layout)
		return err
	})
	return versionEntity(row), err
}

// checkProtected refuses actors other than administrators when the given
// version contains a protected step.
func checkProtected(ctx context.Context, q *dbsql.Queries, actor auth.Identity, id string, version int32) error {
	if actor.Role == "Administrator" {
		return nil
	}
	row, err := q.GetWorkflowVersion(ctx, dbsql.GetWorkflowVersionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id, Version: version})
	if err != nil {
		return err
	}
	if current().protects(row.Definition) {
		return ErrProtected
	}
	return nil
}

// checkReserved refuses actors other than administrators when the workspace
// reserves the definition's steps to administrators.
func checkReserved(ctx context.Context, q *dbsql.Queries, actor auth.Identity, document json.RawMessage) error {
	if actor.Role == "Administrator" || !current().reservable(document) {
		return nil
	}
	reserved, err := q.AgentTasksAdminOnly(ctx, actor.WorkspaceID)
	if err != nil {
		return err
	}
	if reserved {
		return ErrReserved
	}
	return nil
}

// CheckVersionUse decides whether the actor may run or activate a version. It
// refuses an older version when the latest one contains a protected step: the
// older one may lack it. It locks the workflow, so that a version published at
// the same moment counts as well. It also refuses a version with reserved steps
// that no administrator published, such as one from before the workspace
// reserved them.
func CheckVersionUse(ctx context.Context, q *dbsql.Queries, actor auth.Identity, id string, version int32) error {
	latest, err := q.LockLatestVersion(ctx, dbsql.LockLatestVersionParams{WorkspaceID: actor.WorkspaceID, ID: id})
	if err != nil {
		return err
	}
	if latest != version {
		if err := checkProtected(ctx, q, actor, id, latest); err != nil {
			return err
		}
	}
	row, err := q.GetWorkflowVersion(ctx, dbsql.GetWorkflowVersionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id, Version: version})
	if err != nil || row.AdminPublished {
		return err
	}
	return checkReserved(ctx, q, actor, row.Definition)
}

func publish(ctx context.Context, q *dbsql.Queries, actor auth.Identity, id string, version int32, document, layout json.RawMessage) (dbsql.WorkflowVersion, error) {
	if actor.Role != "Administrator" && current().requiresAdministrator(document) {
		return dbsql.WorkflowVersion{}, ErrAdministratorRequired
	}
	if err := checkReserved(ctx, q, actor, document); err != nil {
		return dbsql.WorkflowVersion{}, err
	}
	row, err := q.PublishWorkflowVersion(ctx, dbsql.PublishWorkflowVersionParams{
		WorkspaceID: actor.WorkspaceID, WorkflowID: id, Version: version, Definition: document, Layout: layout, PublishedBy: actor.UserID,
		AdminPublished: actor.Role == "Administrator",
	})
	if err != nil {
		return row, err
	}
	return row, audit(ctx, q, actor, id, "workflow.published")
}

func audit(ctx context.Context, q *dbsql.Queries, actor auth.Identity, id, action string) error {
	var resource pgtype.UUID
	if err := resource.Scan(id); err != nil {
		return err
	}
	return q.AuditResource(ctx, dbsql.AuditResourceParams{
		WorkspaceID: actor.WorkspaceID, ActorID: auth.UUID(actor.UserID), ResourceID: resource, Action: action,
	})
}

func (s *Service) Execute(ctx context.Context, actor auth.Identity, id string, version int32, input json.RawMessage) (Execution, error) {
	if version < 1 {
		return Execution{}, ValidationError("version must be positive")
	}
	if err := ValidateInput(input); err != nil {
		return Execution{}, err
	}
	var row dbsql.WorkflowExecution
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if _, err := q.GetWorkflowVersion(ctx, dbsql.GetWorkflowVersionParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id, Version: version}); err != nil {
			return err
		}
		if err := CheckVersionUse(ctx, q, actor, id, version); err != nil {
			return err
		}
		if err := s.Limits.ReserveExecution(ctx, q, actor.WorkspaceID); err != nil {
			return err
		}
		executionID := credential.NewID()
		job, err := s.client.InsertTx(ctx, tx, JobArgs{ExecutionID: executionID}, nil)
		if err != nil {
			return err
		}
		row, err = q.CreateWorkflowExecution(ctx, dbsql.CreateWorkflowExecutionParams{
			ID: executionID, WorkspaceID: actor.WorkspaceID, WorkflowID: id, Version: version,
			RequestedBy: actor.UserID, JobID: job.Job.ID, Input: input,
		})
		if err != nil {
			return err
		}
		return audit(ctx, q, actor, executionID, "workflow.execution.requested")
	})
	return executionEntity(row, nil), err
}

func (s *Service) Execution(ctx context.Context, workspace, id string) (Execution, error) {
	row, records, err := s.snapshot(ctx, workspace, id)
	if err != nil || (row.Status != queued && row.Status != running) {
		return executionEntity(row, records), err
	}
	job, err := s.client.JobGet(ctx, row.JobID)
	if err != nil && !errors.Is(err, rivertype.ErrNotFound) {
		return Execution{}, err
	}
	if job == nil || job.State == rivertype.JobStateCancelled || job.State == rivertype.JobStateDiscarded || job.State == rivertype.JobStateCompleted {
		// Only in-flight runs are updated. A completed worker may have committed
		// its final checkpoint after the snapshot and before the River lookup.
		if err := dbsql.New(s.pool).InterruptWorkflowExecution(ctx, dbsql.InterruptWorkflowExecutionParams{WorkspaceID: workspace, ID: id}); err != nil {
			return Execution{}, err
		}
		row, records, err = s.snapshot(ctx, workspace, id)
	}
	result := executionEntity(row, records)
	if err == nil && row.Status == running {
		var waiting bool
		waiting, err = dbsql.New(s.pool).ExecutionWaitsForApproval(ctx, id)
		result.WaitingFor = waitingFor(waiting)
	}
	return result, err
}

func (s *Service) snapshot(ctx context.Context, workspace, id string) (dbsql.WorkflowExecution, []dbsql.WorkflowNodeExecution, error) {
	var row dbsql.WorkflowExecution
	var records []dbsql.WorkflowNodeExecution
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		var err error
		row, err = q.GetWorkflowExecution(ctx, dbsql.GetWorkflowExecutionParams{WorkspaceID: workspace, ID: id})
		if err != nil {
			return err
		}
		records, err = q.ListWorkflowNodeExecutions(ctx, id)
		return err
	})
	return row, records, err
}

// ValidateInput applies the limits every execution input must satisfy.
func ValidateInput(input json.RawMessage) error {
	if len(input) > MaxInputBytes {
		return ValidationError("execution input exceeds 64 KiB")
	}
	value, err := decodeJSON(input)
	if _, ok := value.(map[string]any); err != nil || !ok {
		return ValidationError("execution input must be a supported JSON object")
	}
	return nil
}

// EventExecution is an execution requested by a routed event.
type EventExecution struct {
	Workspace   string
	WorkflowID  string
	Version     int32
	RequestedBy string
	EventID     string
	Input       json.RawMessage
	// Limits caps executions per month; a quota.Exceeded error leaves the
	// transaction usable so that the caller can record a suppressed delivery.
	Limits quota.Limits
}

// EnqueueEventTx creates an execution and its River job inside the caller's
// transaction, so that event persistence and job registration commit together.
func EnqueueEventTx(ctx context.Context, tx pgx.Tx, client *river.Client[pgx.Tx], e EventExecution) (string, error) {
	if err := ValidateInput(e.Input); err != nil {
		return "", err
	}
	if err := e.Limits.ReserveExecution(ctx, dbsql.New(tx), e.Workspace); err != nil {
		return "", err
	}
	executionID := credential.NewID()
	job, err := client.InsertTx(ctx, tx, JobArgs{ExecutionID: executionID}, nil)
	if err != nil {
		return "", err
	}
	var event pgtype.UUID
	if err := event.Scan(e.EventID); err != nil {
		return "", err
	}
	_, err = dbsql.New(tx).CreateEventExecution(ctx, dbsql.CreateEventExecutionParams{
		ID: executionID, WorkspaceID: e.Workspace, WorkflowID: e.WorkflowID, Version: e.Version,
		RequestedBy: e.RequestedBy, JobID: job.Job.ID, Input: e.Input, EventID: event,
	})
	return executionID, err
}

// Delete removes a workflow with its trigger, versions, draft and execution
// history. Shared polling streams without other subscribers pause. Only
// administrators may delete one whose runs an auditor may ask for (ADR 0032).
func (s *Service) Delete(ctx context.Context, actor auth.Identity, id string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		name, err := q.LockWorkflow(ctx, dbsql.LockWorkflowParams{WorkspaceID: actor.WorkspaceID, ID: id})
		if err != nil {
			return err
		}
		streams, err := q.DeleteWorkflowTriggers(ctx, dbsql.DeleteWorkflowTriggersParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id})
		if err != nil {
			return err
		}
		for _, stream := range streams {
			if err := q.RefreshStreamInterval(ctx, stream); err != nil {
				return err
			}
		}
		// After the triggers, in the order in which a trigger starts a run.
		if err := q.LockWorkflowVersions(ctx, dbsql.LockWorkflowVersionsParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id}); err != nil {
			return err
		}
		if actor.Role != "Administrator" {
			accountable, err := q.HasAccountableRuns(ctx, dbsql.HasAccountableRunsParams{
				WorkspaceID: actor.WorkspaceID, WorkflowID: id, OrdinaryTypes: current().ordinaryTypes(),
			})
			if err != nil {
				return err
			}
			if accountable {
				return ErrAccountable
			}
		}
		if err := q.DeleteWorkflowExecutionDetails(ctx, dbsql.DeleteWorkflowExecutionDetailsParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id}); err != nil {
			return err
		}
		if err := q.DeleteWorkflowExecutions(ctx, dbsql.DeleteWorkflowExecutionsParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id}); err != nil {
			return err
		}
		if err := q.DeleteWorkflowDefinitions(ctx, dbsql.DeleteWorkflowDefinitionsParams{WorkspaceID: actor.WorkspaceID, WorkflowID: id}); err != nil {
			return err
		}
		if err := q.DeleteWorkflowRow(ctx, dbsql.DeleteWorkflowRowParams{WorkspaceID: actor.WorkspaceID, ID: id}); err != nil {
			return err
		}
		var resource pgtype.UUID
		if err := resource.Scan(id); err != nil {
			return err
		}
		return q.AuditWorkflowDeleted(ctx, dbsql.AuditWorkflowDeletedParams{
			WorkspaceID: actor.WorkspaceID, ActorID: auth.UUID(actor.UserID), ResourceID: resource, Name: name,
		})
	})
}
