package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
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
	r.With(a.signedIn).Get("/api/v1/workspace/notifications", a.notifications)
	r.With(a.signedIn).Put("/api/v1/workspace/notifications", requireRole(administrators, a.setNotifications))
	r.With(a.signedIn).Get("/api/v1/workspace/policies", a.policies)
	r.With(a.signedIn).Put("/api/v1/workspace/policies", requireRole(administrators, a.setPolicies))
	r.With(a.signedIn).Get("/api/v1/reports/approvals", requireRole(administrators, a.exportReport))
	r.With(a.signedIn).Get("/api/v1/audit-logs", requireRole(administrators, a.listAuditLogs))
}

// notificationSettings is the workspace's failure email setting (ADR 0024).
type notificationSettings struct {
	FailureEmail bool `json:"failureEmail"`
	// EmailAvailable is false when the installation cannot send email, so no
	// notification is delivered whatever the setting says.
	EmailAvailable bool       `json:"emailAvailable"`
	LastSentAt     *time.Time `json:"lastSentAt,omitempty"`
}

func (a *api) notifications(w http.ResponseWriter, r *http.Request) {
	settings := notificationSettings{FailureEmail: true, EmailAvailable: a.accounts != nil && a.accounts.Status().PasswordReset}
	row, err := dbsql.New(a.store.DB).GetWorkspaceNotifications(r.Context(), actor(r).WorkspaceID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		internal(w, r, err)
		return
	default:
		settings.FailureEmail = row.FailureEmail
		if row.LastSentAt.Valid {
			settings.LastSentAt = &row.LastSentAt.Time
		}
	}
	respond(w, 200, settings)
}

func (a *api) setNotifications(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FailureEmail *bool `json:"failureEmail"`
	}
	if !readJSON(w, r, &body, 1024) {
		return
	}
	if body.FailureEmail == nil {
		problem(w, 400, "invalid_json")
		return
	}
	who := actor(r)
	err := pgx.BeginFunc(r.Context(), a.store.DB, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.SetWorkspaceNotifications(r.Context(), dbsql.SetWorkspaceNotificationsParams{WorkspaceID: who.WorkspaceID, FailureEmail: *body.FailureEmail}); err != nil {
			return err
		}
		action := "notifications.failure_email_off"
		if *body.FailureEmail {
			action = "notifications.failure_email_on"
		}
		return q.AuditResource(r.Context(), dbsql.AuditResourceParams{
			WorkspaceID: who.WorkspaceID, ActorID: auth.UUID(who.UserID), Action: action, ResourceID: auth.UUID(who.WorkspaceID),
		})
	})
	if err != nil {
		internal(w, r, err)
		return
	}
	a.notifications(w, r)
}
