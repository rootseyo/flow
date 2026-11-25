package server

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type jiraRoutes struct{ service *connection.Service }
type actorContext struct{}

var uuidPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func (a *api) registerConnections(r chi.Router, service *connection.Service) {
	h := jiraRoutes{service: service}
	r.Route("/api/v1/connections", func(r chi.Router) {
		r.Use(a.signedIn, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if actor(r).Role != "Administrator" {
					problem(w, 403, "administrator_required")
					return
				}
				if service == nil {
					problem(w, 503, "jira_disabled")
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		r.Get("/", h.list)
		r.Post("/", h.save)
		r.Route("/{id}", func(r chi.Router) {
			r.Use(validUUID("id", "connection_not_found"))
			r.Get("/", h.detail)
			r.Put("/", h.save)
			r.Delete("/", h.delete)
			r.Post("/test", h.test)
			r.Get("/metadata/{resource}", h.metadata)
			r.Post("/refresh", h.metadata)
			r.Post("/jira", h.execute)
		})
	})
}

func actor(r *http.Request) auth.Identity { return r.Context().Value(actorContext{}).(auth.Identity) }
func ref(r *http.Request) connection.Ref {
	return connection.Ref{ID: chi.URLParam(r, "id"), Workspace: actor(r).WorkspaceID}
}

func (h jiraRoutes) list(w http.ResponseWriter, r *http.Request) {
	after := r.URL.Query().Get("after")
	if after == "" {
		after = "00000000-0000-0000-0000-000000000000"
	}
	if !uuidPattern.MatchString(after) {
		problem(w, 422, "invalid_cursor")
		return
	}
	data, err := h.service.List(r.Context(), actor(r).WorkspaceID, after)
	replyJira(w, r, 200, data, err)
}
func (h jiraRoutes) detail(w http.ResponseWriter, r *http.Request) {
	data, err := h.service.Get(r.Context(), ref(r))
	replyJira(w, r, 200, data, err)
}
func (h jiraRoutes) save(w http.ResponseWriter, r *http.Request) {
	var body connection.Input
	if !readBody(w, r, &body) {
		return
	}
	id := chi.URLParam(r, "id")
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	data, err := h.service.Save(r.Context(), actor(r), id, body)
	replyJira(w, r, status, data, err)
}
func (h jiraRoutes) delete(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil || revision <= 0 {
		problem(w, 422, "invalid_revision")
		return
	}
	err = h.service.Delete(r.Context(), actor(r), ref(r).ID, revision)
	replyJira(w, r, 204, nil, err)
}
func (h jiraRoutes) test(w http.ResponseWriter, r *http.Request) {
	data, err := h.service.Test(r.Context(), ref(r))
	replyJira(w, r, 200, data, err)
}
func (h jiraRoutes) execute(w http.ResponseWriter, r *http.Request) {
	var op jira.Operation
	if !readJSON(w, r, &op, 128<<10) {
		return
	}
	data, err := h.service.Execute(r.Context(), actor(r), ref(r).ID, op)
	replyJira(w, r, 200, data, err)
}
func (h jiraRoutes) metadata(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	start := 0
	if value := query.Get("startAt"); value != "" {
		var err error
		start, err = strconv.Atoi(value)
		if err != nil {
			problem(w, 422, "invalid_metadata_page")
			return
		}
	}
	resource := chi.URLParam(r, "resource")
	refresh := r.Method == http.MethodPost
	if refresh {
		resource = query.Get("resource")
		if resource == "" {
			resource = "projects"
		}
	}
	data, err := h.service.Metadata(r.Context(), ref(r), resource, query.Get("key"), start, refresh)
	replyJira(w, r, 200, data, err)
}

func replyJira(w http.ResponseWriter, r *http.Request, code int, value any, err error) {
	if err == nil {
		if code == 204 {
			w.WriteHeader(code)
		} else {
			respond(w, code, value)
		}
		return
	}
	var validation jira.ErrInput
	var upstream *jira.UpstreamError
	var db *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		problem(w, 404, "connection_not_found")
	case errors.Is(err, connection.ErrConflict):
		problem(w, 409, "stale_connection")
	case errors.As(err, &db) && db.Code == "23505":
		problem(w, 409, "connection_name_in_use")
	case errors.As(err, &validation):
		problem(w, 422, validation.Error())
	case errors.As(err, &upstream):
		if upstream.RetryAfterValue != "" {
			w.Header().Set("Retry-After", upstream.RetryAfterValue)
		}
		switch {
		case upstream.Uncertain:
			problem(w, 502, "jira_write_uncertain")
		case upstream.Status == 429:
			problem(w, 429, "jira_rate_limited")
		case upstream.Status == 401 || upstream.Status == 403:
			problem(w, 422, "jira_access_denied")
		case upstream.Status == 404:
			problem(w, 404, "jira_resource_not_found")
		case upstream.Status >= 400 && upstream.Status < 500:
			problem(w, 422, "jira_request_rejected")
		default:
			problem(w, 502, "jira_unavailable")
		}
	default:
		internal(w, r, err)
	}
}
