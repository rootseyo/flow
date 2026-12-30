package server

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

type integrationRoutes struct {
	polling     *polling.Manager
	connections *connection.Service
}

var administrators = []string{"Administrator"}

func (a *api) registerIntegration(r chi.Router, connections *connection.Service, manager *polling.Manager) {
	h := integrationRoutes{polling: manager, connections: connections}
	r.Group(func(r chi.Router) {
		r.Use(a.signedIn)
		r.Get("/api/v1/connectors", h.connectors)
		r.Get("/api/v1/connection-options", h.options)
		r.Get("/api/v1/workflow-templates", func(w http.ResponseWriter, r *http.Request) {
			respond(w, 200, map[string]any{"items": integrations.Templates()})
		})
		r.Group(func(r chi.Router) {
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if manager == nil {
						problem(w, 503, "workflows_disabled")
						return
					}
					next.ServeHTTP(w, r)
				})
			})
			r.With(validUUID("id", "workflow_not_found")).Route("/api/v1/workflows/{id}/activation", func(r chi.Router) {
				r.Get("/", h.activation)
				r.Put("/", requireRole(runners, h.activate))
				r.Delete("/", requireRole(runners, h.deactivate))
				r.Post("/webhook-token", requireRole(runners, h.rotateWebhook))
			})
			r.Get("/api/v1/events", h.events)
			r.Get("/api/v1/api-usage", h.usage)
		})
		r.Group(func(r chi.Router) {
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if manager == nil || !manager.PollingEnabled() {
						problem(w, 503, "polling_disabled")
						return
					}
					next.ServeHTTP(w, r)
				})
			})
			r.Post("/api/v1/trigger-preview", requireRole(publishers, h.preview))
			r.Get("/api/v1/polling-streams", h.streams)
			r.Route("/api/v1/polling-streams/{id}", func(r chi.Router) {
				r.Use(validUUID("id", "stream_not_found"))
				r.Get("/runs", h.runs)
				r.Post("/poll", requireRole(runners, h.pollNow))
				r.Post("/enable", requireRole(administrators, h.enable))
				r.Post("/disable", requireRole(administrators, h.disable))
				r.Post("/reset", requireRole(administrators, h.reset))
			})
		})
	})
}

func (h integrationRoutes) connectors(w http.ResponseWriter, r *http.Request) {
	if h.connections == nil {
		respond(w, 200, map[string]any{"items": []connection.Descriptor{{Descriptor: (jira.Connector{}).Descriptor()}}})
		return
	}
	respond(w, 200, map[string]any{"items": h.connections.Connectors()})
}

func (h integrationRoutes) options(w http.ResponseWriter, r *http.Request) {
	if h.connections == nil {
		respond(w, 200, map[string]any{"items": []connection.Option{}})
		return
	}
	items, err := h.connections.Options(r.Context(), actor(r).WorkspaceID)
	replyIntegration(w, r, 200, map[string]any{"items": items}, err, "connection_not_found")
}

func (h integrationRoutes) preview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ConnectionID string `json:"connectionId"`
		JQL          string `json:"jql"`
	}
	if !readBody(w, r, &body) {
		return
	}
	if !uuidPattern.MatchString(body.ConnectionID) {
		problem(w, 404, "connection_not_found")
		return
	}
	data, err := h.polling.Preview(r.Context(), actor(r).WorkspaceID, body.ConnectionID, body.JQL)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		replyJira(w, r, 200, nil, err)
		return
	}
	replyIntegration(w, r, 200, data, err, "connection_not_found")
}

func (h integrationRoutes) activation(w http.ResponseWriter, r *http.Request) {
	data, err := h.polling.Activation(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"))
	code := 200
	if data == nil {
		code = 204
	}
	replyIntegration(w, r, code, data, err, "workflow_not_found")
}

func (h integrationRoutes) activate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version           int32 `json:"version"`
		ConfirmHistorical bool  `json:"confirmHistorical"`
	}
	if !readBody(w, r, &body) {
		return
	}
	data, err := h.polling.Activate(r.Context(), actor(r), chi.URLParam(r, "id"), body.Version, body.ConfirmHistorical)
	replyIntegration(w, r, 200, data, err, "version_not_found")
}

func (h integrationRoutes) rotateWebhook(w http.ResponseWriter, r *http.Request) {
	data, err := h.polling.RotateWebhook(r.Context(), actor(r), chi.URLParam(r, "id"))
	replyIntegration(w, r, 200, data, err, "workflow_not_active")
}

func (h integrationRoutes) deactivate(w http.ResponseWriter, r *http.Request) {
	err := h.polling.Deactivate(r.Context(), actor(r), chi.URLParam(r, "id"))
	replyIntegration(w, r, 204, nil, err, "workflow_not_active")
}

func (h integrationRoutes) streams(w http.ResponseWriter, r *http.Request) {
	data, err := h.polling.Streams(r.Context(), actor(r).WorkspaceID)
	replyIntegration(w, r, 200, map[string]any{"items": data}, err, "stream_not_found")
}

func (h integrationRoutes) runs(w http.ResponseWriter, r *http.Request) {
	data, err := h.polling.Runs(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"))
	replyIntegration(w, r, 200, map[string]any{"items": data}, err, "stream_not_found")
}

func (h integrationRoutes) pollNow(w http.ResponseWriter, r *http.Request) {
	replyIntegration(w, r, 204, nil, h.polling.PollNow(r.Context(), actor(r), chi.URLParam(r, "id")), "stream_not_found")
}

func (h integrationRoutes) enable(w http.ResponseWriter, r *http.Request) {
	replyIntegration(w, r, 204, nil, h.polling.SetEnabled(r.Context(), actor(r), chi.URLParam(r, "id"), true), "stream_not_found")
}

func (h integrationRoutes) disable(w http.ResponseWriter, r *http.Request) {
	replyIntegration(w, r, 204, nil, h.polling.SetEnabled(r.Context(), actor(r), chi.URLParam(r, "id"), false), "stream_not_found")
}

func (h integrationRoutes) reset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Checkpoint time.Time `json:"checkpoint"`
		Confirm    bool      `json:"confirm"`
	}
	if !readBody(w, r, &body) {
		return
	}
	err := h.polling.ResetCheckpoint(r.Context(), actor(r), chi.URLParam(r, "id"), body.Checkpoint, body.Confirm)
	replyIntegration(w, r, 204, nil, err, "stream_not_found")
}

func (h integrationRoutes) events(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("connectionId")
	if filter != "" && !uuidPattern.MatchString(filter) {
		problem(w, 422, "invalid_connection_filter")
		return
	}
	data, err := h.polling.Events(r.Context(), actor(r).WorkspaceID, filter)
	replyIntegration(w, r, 200, map[string]any{"items": data}, err, "connection_not_found")
}

func (h integrationRoutes) usage(w http.ResponseWriter, r *http.Request) {
	hours := 24
	if value := r.URL.Query().Get("hours"); value != "" {
		var err error
		if hours, err = strconv.Atoi(value); err != nil || hours < 1 || hours > 24*31 {
			problem(w, 422, "invalid_usage_window")
			return
		}
	}
	data, err := h.polling.Usage(r.Context(), actor(r).WorkspaceID, int32(hours))
	replyIntegration(w, r, 200, map[string]any{"hours": hours, "items": data}, err, "connection_not_found")
}

func replyIntegration(w http.ResponseWriter, r *http.Request, code int, value any, err error, missing string) {
	var input jira.ErrInput
	switch {
	case err == nil && code == 204:
		w.WriteHeader(204)
	case exceeded(w, err):
	case errors.Is(err, polling.ErrConfirmationRequired):
		problem(w, 409, "confirmation_required")
	case errors.Is(err, polling.ErrPollingDisabled):
		problem(w, 503, "polling_disabled")
	case errors.As(err, &input):
		problem(w, 422, input.Error())
	default:
		var validation workflow.ValidationError
		if errors.As(err, &validation) || err == nil || errors.Is(err, pgx.ErrNoRows) || errors.Is(err, workflow.ErrProtected) || errors.Is(err, workflow.ErrReserved) {
			replyWorkflow(w, r, code, value, err, missing)
			return
		}
		internal(w, r, err)
	}
}
