package server

import (
	"errors"
	"net/http"

	"github.com/BrightNetworks-kr/B-Flow/internal/approvals"
	"github.com/go-chi/chi/v5"
)

// WithApprovals serves the requests of approval steps (ADR 0029).
func WithApprovals(service *approvals.Service) Option {
	return func(a *api) { a.approvals = service }
}

func (a *api) registerApprovals(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(a.signedIn, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if a.approvals == nil {
					problem(w, 503, "approvals_disabled")
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		r.Get("/api/v1/approvals", func(w http.ResponseWriter, r *http.Request) {
			list, err := a.approvals.List(r.Context(), actor(r))
			if err != nil {
				internal(w, r, err)
				return
			}
			respond(w, 200, list)
		})
		// Any role may be named as an approver, so the service decides.
		r.With(validUUID("id", "approval_not_found")).Post("/api/v1/approvals/{id}/decision", func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Decision string `json:"decision"`
				Comment  string `json:"comment"`
			}
			if !readJSON(w, r, &body, 4*approvals.MaxComment+1024) {
				return
			}
			err := a.approvals.Decide(r.Context(), actor(r), chi.URLParam(r, "id"), body.Decision, body.Comment)
			if err == nil {
				w.WriteHeader(204)
				return
			}
			for _, known := range []struct {
				err  error
				code int
			}{
				{approvals.ErrNotFound, 404}, {approvals.ErrClosed, 409}, {approvals.ErrNotApprover, 403},
				{approvals.ErrOwnRequest, 403}, {approvals.ErrCommentRequired, 422}, {approvals.ErrInvalid, 422},
			} {
				if errors.Is(err, known.err) {
					problem(w, known.code, known.err.Error())
					return
				}
			}
			internal(w, r, err)
		})
	})
}
