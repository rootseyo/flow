package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/accounts"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// registerMembers serves workspace members, invitations and workspace switching.
func (a *api) registerMembers(r chi.Router) {
	if a.accounts == nil {
		return
	}
	r.Post("/api/v1/invitations/lookup", a.lookupInvitation)
	r.Group(func(r chi.Router) {
		r.Use(a.signedIn)
		r.Get("/api/v1/members", a.members)
		r.Put("/api/v1/members/{user}", requireRole(administrators, a.setMemberRole))
		r.Delete("/api/v1/members/{user}", a.removeMember)
		r.Get("/api/v1/invitations", requireRole(administrators, a.invitations))
		r.Post("/api/v1/invitations", requireRole(administrators, a.invite))
		r.Delete("/api/v1/invitations/{id}", requireRole(administrators, a.revokeInvitation))
		r.Post("/api/v1/invitations/accept", a.acceptInvitation)
		r.Get("/api/v1/account/workspaces", a.workspaces)
		r.Post("/api/v1/auth/workspace", a.switchWorkspace)
	})
}

func (a *api) memberError(w http.ResponseWriter, r *http.Request, err error) {
	for _, known := range []struct {
		err  error
		code int
	}{
		{accounts.ErrInvalidInvitation, 422}, {accounts.ErrAlreadyMember, 409}, {accounts.ErrInvitationLimit, 429},
		{accounts.ErrInvitationEmail, 403}, {accounts.ErrLastAdministrator, 409}, {accounts.ErrMemberNotFound, 404},
		{accounts.ErrNotMember, 404}, {accounts.ErrLinkInvalid, 410}, {accounts.ErrSuspended, 403},
	} {
		if errors.Is(err, known.err) {
			problem(w, known.code, known.err.Error())
			return
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		problem(w, 404, "invitation_not_found")
		return
	}
	internal(w, r, err)
}

func (a *api) members(w http.ResponseWriter, r *http.Request) {
	data, err := a.accounts.Members(r.Context(), actor(r).WorkspaceID)
	if err != nil {
		internal(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"items": data})
}

func (a *api) setMemberRole(w http.ResponseWriter, r *http.Request) {
	var in struct{ Role string }
	if !readBody(w, r, &in) {
		return
	}
	if err := a.accounts.SetMemberRole(r.Context(), actor(r), chi.URLParam(r, "user"), in.Role); err != nil {
		a.memberError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

// removeMember lets Administrators remove members and any member leave.
func (a *api) removeMember(w http.ResponseWriter, r *http.Request) {
	user := chi.URLParam(r, "user")
	if user != actor(r).UserID && actor(r).Role != "Administrator" {
		problem(w, 403, "permission_denied")
		return
	}
	if err := a.accounts.RemoveMember(r.Context(), actor(r), user); err != nil {
		a.memberError(w, r, err)
		return
	}
	if user == actor(r).UserID {
		http.SetCookie(w, a.cookie("", -1))
	}
	w.WriteHeader(204)
}

func (a *api) invitations(w http.ResponseWriter, r *http.Request) {
	data, err := a.accounts.Invitations(r.Context(), actor(r).WorkspaceID)
	if err != nil {
		internal(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"items": data})
}

func (a *api) invite(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Role string }
	if !readBody(w, r, &in) {
		return
	}
	data, err := a.accounts.Invite(r.Context(), actor(r), in.Email, in.Role)
	if err != nil {
		a.memberError(w, r, err)
		return
	}
	respond(w, 201, data)
}

func (a *api) revokeInvitation(w http.ResponseWriter, r *http.Request) {
	if err := a.accounts.RevokeInvitation(r.Context(), actor(r), chi.URLParam(r, "id")); err != nil {
		a.memberError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

// lookupInvitation shows the holder of a link what they were invited to. The
// token travels in the body so that it stays out of access logs.
func (a *api) lookupInvitation(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token string }
	if !readBody(w, r, &in) {
		return
	}
	if !a.limits.allow("invitation:"+a.clientIP(r), time.Now()) {
		w.Header().Set("Retry-After", "60")
		problem(w, 429, "try_later")
		return
	}
	data, err := a.accounts.LookupInvitation(r.Context(), in.Token)
	if err != nil {
		a.memberError(w, r, err)
		return
	}
	respond(w, 200, data)
}

func (a *api) acceptInvitation(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token string }
	if !readBody(w, r, &in) {
		return
	}
	token, err := a.accounts.AcceptInvitation(r.Context(), actor(r), in.Token)
	if err != nil {
		a.memberError(w, r, err)
		return
	}
	a.endCurrentSession(r)
	http.SetCookie(w, a.cookie(token, int(auth.SessionLifetime.Seconds())))
	w.WriteHeader(204)
}

func (a *api) workspaces(w http.ResponseWriter, r *http.Request) {
	data, err := a.accounts.Workspaces(r.Context(), actor(r).UserID)
	if err != nil {
		internal(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"items": data, "current": actor(r).WorkspaceID})
}

func (a *api) switchWorkspace(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID string `json:"workspaceId"`
	}
	if !readBody(w, r, &in) {
		return
	}
	c, _ := r.Cookie(cookieName)
	token, err := a.accounts.SwitchWorkspace(r.Context(), actor(r), c.Value, in.WorkspaceID)
	if err != nil {
		a.memberError(w, r, err)
		return
	}
	http.SetCookie(w, a.cookie(token, int(auth.SessionLifetime.Seconds())))
	w.WriteHeader(204)
}

// endCurrentSession revokes the caller's session after a new one was issued.
func (a *api) endCurrentSession(r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		_ = a.store.Logout(r.Context(), c.Value)
	}
}
