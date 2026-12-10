package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type jiraRoutes struct{ service *connection.Service }
type actorContext struct{}

var uuidPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func (a *api) registerConnections(r chi.Router, service *connection.Service) {
	h := jiraRoutes{service: service}
	r.Get(connection.CallbackPath, a.connectionCallback(service))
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
		r.Post("/jira-cloud/authorize", a.authorizeJiraCloud(service))
		r.Get("/jira-cloud/sites", h.jiraCloudSites)
		r.Post("/jira-cloud/sites", a.selectJiraCloudSite(service))
		r.Route("/{id}", func(r chi.Router) {
			r.Use(validUUID("id", "connection_not_found"))
			r.Get("/", h.detail)
			r.Put("/", h.save)
			r.Delete("/", h.delete)
			r.Post("/test", h.test)
			r.Post("/authorize", a.authorizeConnection(service))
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
	case exceeded(w, err):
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
		var classified connector.ClassifiedError
		if !errors.As(err, &classified) {
			internal(w, r, err)
			return
		}
		switch classified.Class() {
		case connector.ErrAuthentication, connector.ErrPermission:
			problem(w, 422, "connection_access_denied")
		case connector.ErrRateLimited:
			problem(w, 429, "connection_rate_limited")
		case connector.ErrInvalidRequest:
			problem(w, 422, "connection_request_rejected")
		default:
			problem(w, 502, "connection_unavailable")
		}
	}
}

const connectionBindingCookie = "brightflow_connect"
const jiraCloudSiteCookie = "brightflow_jira_sites"

func (a *api) connectionBinding(value string, age int) *http.Cookie {
	return &http.Cookie{Name: connectionBindingCookie, Value: value, Path: connection.CallbackPath, HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode, MaxAge: age}
}

func (a *api) jiraCloudSiteBinding(value string, age int) *http.Cookie {
	return &http.Cookie{Name: jiraCloudSiteCookie, Value: value, Path: "/api/v1/connections/jira-cloud/sites", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode, MaxAge: age}
}

func (a *api) authorizeJiraCloud(service *connection.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started, err := service.BeginJiraCloudConnection(r.Context(), actor(r))
		if err != nil {
			replyJira(w, r, 200, nil, err)
			return
		}
		http.SetCookie(w, a.jiraCloudSiteBinding("", -1))
		http.SetCookie(w, a.connectionBinding(started.Binding, 600))
		respond(w, 200, started)
	}
}

func (h jiraRoutes) jiraCloudSites(w http.ResponseWriter, r *http.Request) {
	items := []connection.JiraCloudSite{}
	binding, err := r.Cookie(jiraCloudSiteCookie)
	if err == nil {
		items, err = h.service.JiraCloudSiteChoices(r.Context(), actor(r), binding.Value)
		if err != nil {
			replyJira(w, r, 200, nil, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, map[string]any{"items": items})
}

func (a *api) selectJiraCloudSite(service *connection.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SiteID string `json:"siteId"`
		}
		if !readJSON(w, r, &body, 1024) {
			return
		}
		binding, err := r.Cookie(jiraCloudSiteCookie)
		if err != nil {
			problem(w, 422, "jira_cloud_choice_expired")
			return
		}
		id, err := service.SelectJiraCloudSite(r.Context(), actor(r), binding.Value, body.SiteID)
		if err == nil {
			http.SetCookie(w, a.jiraCloudSiteBinding("", -1))
		}
		replyJira(w, r, 201, map[string]string{"id": id}, err)
	}
}

// authorizeConnection starts the OAuth authorization of a connection. The
// browser keeps a binding cookie that the callback must present.
func (a *api) authorizeConnection(service *connection.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started, err := service.BeginAuthorization(r.Context(), actor(r), chi.URLParam(r, "id"))
		if err != nil {
			replyJira(w, r, 200, nil, err)
			return
		}
		http.SetCookie(w, a.connectionBinding(started.Binding, 600))
		respond(w, 200, started)
	}
}

// connectionCallback completes an authorization and returns to the Connections page.
func (a *api) connectionCallback(service *connection.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, a.connectionBinding("", -1))
		query := r.URL.Query()
		if service == nil || query.Get("error") != "" {
			http.Redirect(w, r, "/?connection_error=authorization_cancelled", http.StatusSeeOther)
			return
		}
		binding, _ := r.Cookie(connectionBindingCookie)
		value := ""
		if binding != nil {
			value = binding.Value
		}
		id, err := service.CompleteJiraCloudConnection(r.Context(), query.Get("state"), value, query.Get("code"))
		if errors.Is(err, pgx.ErrNoRows) {
			id, err = service.CompleteAuthorization(r.Context(), query.Get("state"), value, query.Get("code"))
		} else if err == nil && id == "" {
			http.SetCookie(w, a.jiraCloudSiteBinding(value, 600))
			http.Redirect(w, r, "/connections", http.StatusSeeOther)
			return
		}
		var validation jira.ErrInput
		var limit quota.Exceeded
		switch {
		case err == nil:
			http.Redirect(w, r, "/?connection="+url.QueryEscape(id), http.StatusSeeOther)
		case errors.As(err, &validation):
			http.Redirect(w, r, "/?connection_error="+url.QueryEscape(validation.Error()), http.StatusSeeOther)
		case errors.As(err, &limit):
			http.Redirect(w, r, "/?connection_error="+url.QueryEscape(limit.Code), http.StatusSeeOther)
		default:
			if !errors.Is(err, connection.ErrAuthorizationFailed) {
				slog.Error("Connection authorization failed", "error_type", fmt.Sprintf("%T", err), "request_id", middleware.GetReqID(r.Context()))
			}
			http.Redirect(w, r, "/?connection_error=authorization_failed", http.StatusSeeOther)
		}
	}
}
