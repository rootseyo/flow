package server

import (
	"net/http"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/go-chi/chi/v5"
)

func (a *api) registerSystem(r chi.Router, health *system.Service) {
	r.With(a.signedIn).Get("/api/v1/system/health", func(w http.ResponseWriter, r *http.Request) {
		report, err := health.Health(r.Context(), actor(r).WorkspaceID)
		if err != nil {
			internal(w, r, err)
			return
		}
		respond(w, 200, report)
	})
	r.With(a.signedIn).Get("/api/v1/workspace/usage", func(w http.ResponseWriter, r *http.Request) {
		report, err := a.usage.Usage(r.Context(), dbsql.New(a.store.DB), actor(r).WorkspaceID)
		if err != nil {
			internal(w, r, err)
			return
		}
		respond(w, 200, report)
	})
}
