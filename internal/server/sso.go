package server

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/sso"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// bindingCookie ties a pending SSO login to the browser that started it.
const bindingCookie = "brightflow_sso"

func (a *api) registerSSO(r chi.Router) {
	if a.sso == nil {
		return
	}
	r.Get("/api/auth/sso/start", a.ssoStart)
	r.Get("/api/auth/sso/callback", a.ssoCallback)
}

func (a *api) binding(value string, age int) *http.Cookie {
	return &http.Cookie{Name: bindingCookie, Value: value, Path: "/api/auth/sso", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode, MaxAge: age}
}

func (a *api) ssoStart(w http.ResponseWriter, r *http.Request) {
	// No per-address limit here: behind the reverse proxy every user shares one
	// address. Bright SSO limits sign-in attempts per account and per client IP,
	// and pending logins expire after ten minutes.
	target, binding, err := a.sso.Begin(r.Context())
	if err != nil {
		internal(w, r, err)
		return
	}
	http.SetCookie(w, a.binding(binding, 600))
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (a *api) ssoCallback(w http.ResponseWriter, r *http.Request) {
	binding := ""
	if c, err := r.Cookie(bindingCookie); err == nil {
		binding = c.Value
	}
	http.SetCookie(w, a.binding("", -1))
	w.Header().Set("Referrer-Policy", "no-referrer")
	token, err := a.sso.Complete(r.Context(), r.URL.Query(), binding)
	if err != nil {
		code := sso.ErrFailed
		for _, known := range []error{sso.ErrDenied, sso.ErrConsent, sso.ErrDisabled, sso.ErrSuspended, sso.ErrBadRequest} {
			if errors.Is(err, known) {
				code = known
			}
		}
		if code == sso.ErrFailed {
			slog.Warn("SSO sign-in failed", "error", err, "request_id", middleware.GetReqID(r.Context()))
		}
		// The code is removed from the address bar by redirecting to a fixed page.
		http.Redirect(w, r, "/?sso_error="+url.QueryEscape(code.Error()), http.StatusSeeOther)
		return
	}
	http.SetCookie(w, a.cookie(token, int(auth.SessionLifetime.Seconds())))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
