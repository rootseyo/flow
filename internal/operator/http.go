package operator

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// MinTokenLength is the shortest accepted operator token.
const MinTokenLength = 32

// Handler serves /operator/v1. Every request needs "Authorization: Bearer <token>".
func Handler(service *Service, token string) http.Handler {
	want := sha256.Sum256([]byte(token))
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			given, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			got := sha256.Sum256([]byte(given))
			if !ok || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				reply(w, r, 401, nil, errors.New("unauthorized"))
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Get("/operator/v1/overview", func(w http.ResponseWriter, r *http.Request) {
		data, err := service.Overview(r.Context())
		reply(w, r, 200, data, err)
	})
	r.Get("/operator/v1/health", func(w http.ResponseWriter, r *http.Request) {
		data, err := service.Health(r.Context())
		reply(w, r, 200, data, err)
	})
	r.Get("/operator/v1/workspaces", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		data, err := service.Workspaces(r.Context(), WorkspaceFilter{Query: q.Get("q"), Status: q.Get("status"), Cursor: q.Get("cursor")})
		reply(w, r, 200, data, err)
	})
	r.Get("/operator/v1/workspaces/{id}", func(w http.ResponseWriter, r *http.Request) {
		data, err := service.Workspace(r.Context(), chi.URLParam(r, "id"))
		reply(w, r, 200, data, err)
	})
	r.Post("/operator/v1/workspaces/{id}/suspend", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Reason string `json:"reason"`
		}
		if !read(w, r, &body) {
			return
		}
		reply(w, r, 204, nil, service.Suspend(r.Context(), chi.URLParam(r, "id"), body.Reason))
	})
	r.Put("/operator/v1/workspaces/{id}/plan", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Plan string `json:"plan"`
		}
		if !read(w, r, &body) {
			return
		}
		reply(w, r, 204, nil, service.SetPlan(r.Context(), chi.URLParam(r, "id"), body.Plan))
	})
	r.Post("/operator/v1/workspaces/{id}/resume", func(w http.ResponseWriter, r *http.Request) {
		reply(w, r, 204, nil, service.Resume(r.Context(), chi.URLParam(r, "id")))
	})
	r.Put("/operator/v1/workspaces/{id}/members/{user}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Role string `json:"role"`
		}
		if !read(w, r, &body) {
			return
		}
		reply(w, r, 204, nil, service.SetRole(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "user"), body.Role))
	})
	r.Post("/operator/v1/users/{id}/disable", func(w http.ResponseWriter, r *http.Request) {
		reply(w, r, 204, nil, service.SetUserDisabled(r.Context(), chi.URLParam(r, "id"), true))
	})
	r.Post("/operator/v1/users/{id}/enable", func(w http.ResponseWriter, r *http.Request) {
		reply(w, r, 204, nil, service.SetUserDisabled(r.Context(), chi.URLParam(r, "id"), false))
	})
	return r
}

func read(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil || dec.Decode(new(any)) != io.EOF {
		reply(w, r, 0, nil, ErrInvalid)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, r *http.Request, code int, value any, err error) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case err == nil && code == 204:
		w.WriteHeader(204)
		return
	case err == nil:
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(value)
		return
	case err.Error() == "unauthorized":
		code = 401
	case errors.Is(err, ErrNotFound):
		code = 404
	case errors.Is(err, ErrInvalid):
		code = 422
	case errors.Is(err, ErrLastAdministrator):
		code = 409
	default:
		slog.Error("Operator request failed", "request_id", middleware.GetReqID(r.Context()), "path", r.URL.Path, "error", err)
		code, err = 500, errors.New("internal_error")
	}
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
