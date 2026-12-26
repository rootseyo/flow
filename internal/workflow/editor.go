package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
)

const maxLayoutBytes = 32 << 10

var ErrDraftConflict = errors.New("workflow draft conflicts")

// Layout stores editor positions separately from the executable definition.
type Layout struct {
	Nodes map[string]Position `json:"nodes"`
}

type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Draft struct {
	WorkflowID  string          `json:"workflowId"`
	Definition  json.RawMessage `json:"definition"`
	Layout      json.RawMessage `json:"layout"`
	BaseVersion int32           `json:"baseVersion"`
	Revision    int64           `json:"revision"`
	UpdatedAt   time.Time       `json:"updatedAt"`
	// Problem holds the validation message of an invalid draft and is empty otherwise.
	Problem string `json:"problem"`
}

type DraftInput struct {
	Revision    int64           `json:"revision"`
	BaseVersion int32           `json:"baseVersion"`
	Definition  json.RawMessage `json:"definition"`
	Layout      json.RawMessage `json:"layout"`
}

// normalizeLayout accepts an empty layout and rejects anything other than finite node coordinates.
func normalizeLayout(document json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(document)) == 0 || string(bytes.TrimSpace(document)) == "null" {
		return json.RawMessage(`{"nodes":{}}`), nil
	}
	if len(document) > maxLayoutBytes {
		return nil, ValidationError("layout exceeds 32 KiB")
	}
	var layout Layout
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&layout); err != nil || decoder.More() {
		return nil, ValidationError("layout must contain node positions only")
	}
	if layout.Nodes == nil {
		layout.Nodes = map[string]Position{}
	}
	if len(layout.Nodes) > 64 {
		return nil, ValidationError("layout contains too many nodes")
	}
	for id, p := range layout.Nodes {
		if len(id) > 64 || math.Abs(p.X) > 1e6 || math.Abs(p.Y) > 1e6 {
			return nil, ValidationError("layout position is out of range")
		}
	}
	return json.Marshal(layout)
}

func draftEntity(row dbsql.WorkflowDraft) Draft {
	draft := Draft{
		WorkflowID: row.WorkflowID, Definition: row.Definition, Layout: row.Layout,
		BaseVersion: row.BaseVersion, Revision: row.Revision, UpdatedAt: row.UpdatedAt.Time,
	}
	if err := Validate(row.Definition); err != nil {
		draft.Problem = err.Error()
	}
	return draft
}

// Draft returns the saved draft, or the latest version as revision 0 when no draft exists.
func (s *Service) Draft(ctx context.Context, workspace, id string) (Draft, error) {
	q := dbsql.New(s.pool)
	row, err := q.GetWorkflowDraft(ctx, dbsql.GetWorkflowDraftParams{WorkspaceID: workspace, WorkflowID: id})
	if err == nil {
		return draftEntity(row), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, err
	}
	latest, err := q.GetLatestWorkflowVersion(ctx, dbsql.GetLatestWorkflowVersionParams{WorkspaceID: workspace, ID: id})
	if err != nil {
		return Draft{}, err
	}
	return Draft{
		WorkflowID: id, Definition: latest.Definition, Layout: latest.Layout,
		BaseVersion: latest.Version, UpdatedAt: latest.CreatedAt.Time,
	}, nil
}

// SaveDraft stores work in progress. The definition only has to be a bounded JSON object.
func (s *Service) SaveDraft(ctx context.Context, actor auth.Identity, id string, input DraftInput) (Draft, error) {
	if input.Revision < 0 || input.BaseVersion < 1 {
		return Draft{}, ValidationError("revision and baseVersion are required")
	}
	if len(input.Definition) > MaxDefinitionBytes {
		return Draft{}, ValidationError("workflow definition exceeds 128 KiB")
	}
	if value, err := decodeJSON(input.Definition); err != nil {
		return Draft{}, ValidationError("draft definition must be a JSON object")
	} else if _, ok := value.(map[string]any); !ok {
		return Draft{}, ValidationError("draft definition must be a JSON object")
	}
	layout, err := normalizeLayout(input.Layout)
	if err != nil {
		return Draft{}, err
	}
	var row dbsql.WorkflowDraft
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if _, err := q.GetWorkflow(ctx, dbsql.GetWorkflowParams{WorkspaceID: actor.WorkspaceID, ID: id}); err != nil {
			return err
		}
		var err error
		if input.Revision == 0 {
			row, err = q.InsertWorkflowDraft(ctx, dbsql.InsertWorkflowDraftParams{
				WorkspaceID: actor.WorkspaceID, WorkflowID: id, Definition: input.Definition, Layout: layout,
				BaseVersion: input.BaseVersion, UpdatedBy: actor.UserID,
			})
		} else {
			row, err = q.UpdateWorkflowDraft(ctx, dbsql.UpdateWorkflowDraftParams{
				WorkspaceID: actor.WorkspaceID, WorkflowID: id, Definition: input.Definition, Layout: layout,
				BaseVersion: input.BaseVersion, UpdatedBy: actor.UserID, ExpectedRevision: input.Revision,
			})
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDraftConflict
		}
		return err
	})
	return draftEntity(row), err
}

func (s *Service) ListExecutions(ctx context.Context, workspace, id string) ([]Execution, error) {
	q := dbsql.New(s.pool)
	if _, err := q.GetWorkflow(ctx, dbsql.GetWorkflowParams{WorkspaceID: workspace, ID: id}); err != nil {
		return nil, err
	}
	rows, err := q.ListWorkflowExecutions(ctx, dbsql.ListWorkflowExecutionsParams{WorkspaceID: workspace, WorkflowID: id})
	if err != nil {
		return nil, err
	}
	result := make([]Execution, 0, len(rows))
	for _, row := range rows {
		entity := executionEntity(row.WorkflowExecution, nil)
		entity.WaitingFor = waitingFor(row.WaitingApproval)
		result = append(result, entity)
	}
	return result, nil
}

// SampleInputs are inputs the editor offers for a test run: the input of the
// workflow's latest event-started run, and the example of a trigger type.
type SampleInputs struct {
	Latest  *LatestInput    `json:"latest,omitempty"`
	Example json.RawMessage `json:"example,omitempty"`
}

type LatestInput struct {
	ExecutionID string          `json:"executionId"`
	CreatedAt   time.Time       `json:"createdAt"`
	Input       json.RawMessage `json:"input"`
}

func (s *Service) SampleInputs(ctx context.Context, workspace, id, trigger string) (SampleInputs, error) {
	q := dbsql.New(s.pool)
	if _, err := q.GetWorkflow(ctx, dbsql.GetWorkflowParams{WorkspaceID: workspace, ID: id}); err != nil {
		return SampleInputs{}, err
	}
	var result SampleInputs
	if example, ok := SampleInput(trigger); ok {
		result.Example = example
	}
	row, err := q.LatestEventInput(ctx, dbsql.LatestEventInputParams{WorkspaceID: workspace, WorkflowID: id})
	if err == nil {
		result.Latest = &LatestInput{ExecutionID: row.ID, CreatedAt: row.CreatedAt.Time, Input: row.Input}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return SampleInputs{}, err
	}
	return result, nil
}
