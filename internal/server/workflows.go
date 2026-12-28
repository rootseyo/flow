package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const maxWorkflowBody = workflow.MaxDefinitionBytes + 4096

var (
	publishers = []string{"Administrator", "Editor"}
	runners    = []string{"Administrator", "Operator", "Editor"}
)

type workflowRoutes struct {
	service *workflow.Service
	streams chan struct{}
}

// signedIn resolves the session and stores the identity for actor().
// signedIn requires a session whose account has accepted the published terms
// and privacy policy. Until it accepts them again, only the routes wrapped by
// signedInPendingPolicies answer.
func (a *api) signedIn(next http.Handler) http.Handler { return a.session(next, false) }

// signedInPendingPolicies requires a session but also admits an account that
// still has to accept changed policies: reading and deleting the account and
// recording the acceptance.
func (a *api) signedInPendingPolicies(next http.Handler) http.Handler { return a.session(next, true) }

func (a *api) session(next http.Handler, pendingAllowed bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, err := a.identity(r)
		if errors.Is(err, auth.ErrDenied) {
			problem(w, 401, "sign_in_required")
			return
		}
		if err != nil {
			internal(w, r, err)
			return
		}
		if !pendingAllowed && a.accounts.PoliciesPending(identity) {
			problem(w, 403, "policies_acceptance_required")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorContext{}, identity)))
	})
}

func requireRole(roles []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(roles, actor(r).Role) {
			problem(w, 403, "permission_denied")
			return
		}
		next(w, r)
	}
}

func validUUID(param, missing string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !uuidPattern.MatchString(chi.URLParam(r, param)) {
				problem(w, 404, missing)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (a *api) registerWorkflows(r chi.Router, service *workflow.Service) {
	h := workflowRoutes{service: service, streams: make(chan struct{}, maxStreams)}
	r.Group(func(r chi.Router) {
		r.Use(a.signedIn, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if service == nil {
					problem(w, 503, "workflows_disabled")
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		r.Get("/api/v1/workflow-schema", h.schema)
		r.Post("/api/v1/workflow-schema/validate", h.validate)
		r.Get("/api/v1/workflows", h.list)
		r.Post("/api/v1/workflows", requireRole(publishers, h.create))
		r.Route("/api/v1/workflows/{id}", func(r chi.Router) {
			r.Use(validUUID("id", "workflow_not_found"))
			r.Get("/", h.detail)
			r.Patch("/", requireRole(publishers, h.rename))
			r.Delete("/", requireRole(publishers, h.remove))
			r.Get("/draft", h.draft)
			r.Put("/draft", requireRole(publishers, h.saveDraft))
			r.Get("/executions", h.executions)
			r.Get("/sample-inputs", h.sampleInputs)
			r.Post("/versions", requireRole(publishers, h.publish))
			r.Get("/versions/{version}", h.version)
			r.Post("/versions/{version}/executions", requireRole(runners, h.execute))
		})
		r.Get("/api/v1/executions", h.history)
		r.With(validUUID("id", "execution_not_found")).Get("/api/v1/executions/{id}", h.execution)
		r.With(validUUID("id", "execution_not_found")).Get("/api/v1/executions/{id}/events", h.events)
	})
}

func (h workflowRoutes) schema(w http.ResponseWriter, r *http.Request) {
	respond(w, 200, map[string]any{"schema": workflow.Schema(), "nodeTypes": workflow.NodeTypes()})
}

func (h workflowRoutes) validate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Definition json.RawMessage `json:"definition"`
	}
	if !readJSON(w, r, &body, maxWorkflowBody) {
		return
	}
	replyWorkflow(w, r, 200, map[string]bool{"valid": true}, workflow.Validate(body.Definition), "")
}

func (h workflowRoutes) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	cursor := r.URL.Query().Get("cursor")
	data, err := h.service.List(r.Context(), actor(r).WorkspaceID, q, cursor)
	var validation workflow.ValidationError
	if errors.As(err, &validation) && string(validation) == "invalid_cursor" {
		problem(w, 422, "invalid_cursor")
		return
	}
	replyWorkflow(w, r, 200, data, err, "workflow_not_found")
}

func (h workflowRoutes) rename(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &body, maxWorkflowBody) {
		return
	}
	data, err := h.service.Rename(r.Context(), actor(r), chi.URLParam(r, "id"), body.Name)
	replyWorkflow(w, r, 200, data, err, "workflow_not_found")
}

func (h workflowRoutes) create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name       string          `json:"name"`
		Definition json.RawMessage `json:"definition"`
		Layout     json.RawMessage `json:"layout"`
	}
	if !readJSON(w, r, &body, maxWorkflowBody) {
		return
	}
	data, err := h.service.Create(r.Context(), actor(r), body.Name, body.Definition, body.Layout)
	replyWorkflow(w, r, 201, data, err, "workflow_not_found")
}

func (h workflowRoutes) remove(w http.ResponseWriter, r *http.Request) {
	err := h.service.Delete(r.Context(), actor(r), chi.URLParam(r, "id"))
	if err == nil {
		w.WriteHeader(204)
		return
	}
	replyWorkflow(w, r, 204, nil, err, "workflow_not_found")
}

func (h workflowRoutes) detail(w http.ResponseWriter, r *http.Request) {
	data, err := h.service.Get(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"))
	replyWorkflow(w, r, 200, data, err, "workflow_not_found")
}

func (h workflowRoutes) publish(w http.ResponseWriter, r *http.Request) {
	var body workflow.PublishInput
	if !readJSON(w, r, &body, maxWorkflowBody) {
		return
	}
	data, err := h.service.Publish(r.Context(), actor(r), chi.URLParam(r, "id"), body)
	replyWorkflow(w, r, 201, data, err, "workflow_not_found")
}

func versionParam(w http.ResponseWriter, r *http.Request) (int32, bool) {
	version, err := strconv.ParseInt(chi.URLParam(r, "version"), 10, 32)
	if err != nil || version < 1 {
		problem(w, 404, "version_not_found")
		return 0, false
	}
	return int32(version), true
}

func (h workflowRoutes) version(w http.ResponseWriter, r *http.Request) {
	version, ok := versionParam(w, r)
	if !ok {
		return
	}
	data, err := h.service.GetVersion(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"), version)
	replyWorkflow(w, r, 200, data, err, "version_not_found")
}

func (h workflowRoutes) execute(w http.ResponseWriter, r *http.Request) {
	version, ok := versionParam(w, r)
	if !ok {
		return
	}
	var body struct {
		Input json.RawMessage `json:"input"`
	}
	if !readJSON(w, r, &body, workflow.MaxInputBytes+4096) {
		return
	}
	if body.Input == nil {
		body.Input = json.RawMessage(`{}`)
	}
	data, err := h.service.Execute(r.Context(), actor(r), chi.URLParam(r, "id"), version, body.Input)
	replyWorkflow(w, r, 202, data, err, "version_not_found")
}

func (h workflowRoutes) sampleInputs(w http.ResponseWriter, r *http.Request) {
	trigger := r.URL.Query().Get("trigger")
	if len(trigger) > 100 {
		problem(w, 400, "invalid_trigger")
		return
	}
	data, err := h.service.SampleInputs(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"), trigger)
	replyWorkflow(w, r, 200, data, err, "workflow_not_found")
}

func (h workflowRoutes) execution(w http.ResponseWriter, r *http.Request) {
	data, err := h.service.Execution(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"))
	replyWorkflow(w, r, 200, data, err, "execution_not_found")
}

func (h workflowRoutes) draft(w http.ResponseWriter, r *http.Request) {
	data, err := h.service.Draft(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"))
	replyWorkflow(w, r, 200, data, err, "workflow_not_found")
}

func (h workflowRoutes) saveDraft(w http.ResponseWriter, r *http.Request) {
	var body workflow.DraftInput
	if !readJSON(w, r, &body, maxWorkflowBody) {
		return
	}
	data, err := h.service.SaveDraft(r.Context(), actor(r), chi.URLParam(r, "id"), body)
	replyWorkflow(w, r, 200, data, err, "workflow_not_found")
}

func (h workflowRoutes) history(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := workflow.HistoryFilter{Status: query.Get("status"), WorkflowID: query.Get("workflowId"), Cursor: query.Get("cursor")}
	if filter.WorkflowID != "" && !uuidPattern.MatchString(filter.WorkflowID) {
		problem(w, 422, "invalid_execution_filter")
		return
	}
	data, err := h.service.History(r.Context(), actor(r).WorkspaceID, filter)
	if errors.Is(err, workflow.ErrInvalidHistoryFilter) {
		problem(w, 422, "invalid_execution_filter")
		return
	}
	replyWorkflow(w, r, 200, data, err, "execution_not_found")
}

func (h workflowRoutes) executions(w http.ResponseWriter, r *http.Request) {
	data, err := h.service.ListExecutions(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"))
	replyWorkflow(w, r, 200, map[string]any{"items": data}, err, "workflow_not_found")
}

func replyWorkflow(w http.ResponseWriter, r *http.Request, code int, value any, err error, missing string) {
	var validation workflow.ValidationError
	switch {
	case exceeded(w, err):
	case err == nil:
		respond(w, code, value)
	case errors.Is(err, pgx.ErrNoRows):
		problem(w, 404, missing)
	case errors.Is(err, workflow.ErrVersionConflict):
		problem(w, 409, "stale_workflow_version")
	case errors.Is(err, workflow.ErrDraftConflict):
		problem(w, 409, "stale_workflow_draft")
	case errors.Is(err, workflow.ErrAdministratorRequired):
		problem(w, 403, "administrator_required_for_step")
	case errors.Is(err, workflow.ErrProtected):
		problem(w, 403, "administrator_required_for_approval")
	case errors.Is(err, workflow.ErrReserved):
		problem(w, 403, "administrator_required_for_agent_task")
	case errors.Is(err, workflow.ErrAccountable):
		problem(w, 403, "administrator_required_to_delete")
	case errors.As(err, &validation):
		respond(w, 422, map[string]string{"error": "invalid_workflow", "detail": validation.Error()})
	default:
		internal(w, r, err)
	}
}
