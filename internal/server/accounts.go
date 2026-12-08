package server

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/BrightNetworks-kr/B-Flow/internal/accounts"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// bindingCookie ties a pending Google sign-in to the browser that started it.
const bindingCookie = "brightflow_oauth"

func (a *api) registerAccounts(r chi.Router) {
	r.Get("/api/v1/auth/options", a.authOptions)
	if a.accounts == nil {
		return
	}
	r.Post("/api/v1/auth/signup", a.signup)
	r.Post("/api/v1/auth/verification", a.resendVerification)
	r.Get("/api/auth/verify", a.verify)
	r.Post("/api/v1/auth/password-reset", a.requestReset)
	r.Post("/api/v1/auth/password-reset/confirm", a.confirmReset)
	r.Get("/api/auth/google/start", a.googleStart)
	r.Get("/api/auth/google/callback", a.googleCallback)
	r.Get("/api/auth/email", a.confirmEmailChange)
	r.Group(func(r chi.Router) {
		r.Use(a.signedIn)
		r.Put("/api/v1/account", a.renameAccount)
		r.Post("/api/v1/account/password", a.changePassword)
		r.Post("/api/v1/account/email", a.requestEmailChange)
		r.Post("/api/v1/account/google", a.linkGoogle)
		r.Post("/api/v1/account/google/unlink", a.unlinkGoogle)
	})
	// An account asked to accept changed policies can still read its account,
	// accept them, or refuse them by deleting the account.
	r.Group(func(r chi.Router) {
		r.Use(a.signedInPendingPolicies)
		r.Get("/api/v1/account", a.account)
		r.Post("/api/v1/account/delete", a.deleteAccount)
		r.Post("/api/v1/account/policies", a.acceptPolicies)
	})
}

func (a *api) acceptPolicies(w http.ResponseWriter, r *http.Request) {
	var in struct{ TermsVersion, PrivacyVersion string }
	if !readBody(w, r, &in) {
		return
	}
	if err := a.accounts.AcceptPolicies(r.Context(), actor(r), in.TermsVersion, in.PrivacyVersion); err != nil {
		a.accountError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (a *api) authOptions(w http.ResponseWriter, r *http.Request) {
	if a.accounts == nil {
		respond(w, 200, accounts.Status{})
		return
	}
	respond(w, 200, a.accounts.Status())
}

// accountError maps service errors to responses. Unknown errors are internal.
func (a *api) accountError(w http.ResponseWriter, r *http.Request, err error) {
	for _, known := range []struct {
		err  error
		code int
	}{
		{accounts.ErrInvalidSignup, 422}, {accounts.ErrPassword, 422}, {accounts.ErrPolicies, 422},
		{accounts.ErrSignupClosed, 403}, {accounts.ErrMailUnavailable, 503}, {accounts.ErrLinkInvalid, 410},
		{accounts.ErrWrongPassword, 403}, {accounts.ErrConfirm, 422}, {accounts.ErrSharedWorkspace, 409},
		{accounts.ErrPasswordRequired, 409}, {accounts.ErrSameEmail, 422}, {accounts.ErrGoogleLinked, 409},
	} {
		if errors.Is(err, known.err) {
			problem(w, known.code, known.err.Error())
			return
		}
	}
	internal(w, r, err)
}

func (a *api) signup(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Password, Name, TermsVersion, PrivacyVersion string }
	if !readBody(w, r, &in) {
		return
	}
	if !a.admit(w, r, "signup:"+accounts.NormalizeEmail(in.Email)) {
		return
	}
	defer func() { <-a.hashes }()
	err := a.accounts.Signup(r.Context(), accounts.SignupInput{Email: in.Email, Password: in.Password, Name: in.Name, TermsVersion: in.TermsVersion, PrivacyVersion: in.PrivacyVersion})
	if err != nil {
		a.accountError(w, r, err)
		return
	}
	// The same answer whether or not the address already had an account.
	w.WriteHeader(202)
}

func (a *api) resendVerification(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email string }
	if !readBody(w, r, &in) || !a.admit(w, r, "signup:"+accounts.NormalizeEmail(in.Email)) {
		return
	}
	defer func() { <-a.hashes }()
	if err := a.accounts.ResendVerification(r.Context(), in.Email); err != nil {
		a.accountError(w, r, err)
		return
	}
	w.WriteHeader(202)
}

func (a *api) requestReset(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email string }
	if !readBody(w, r, &in) || !a.admit(w, r, "reset:"+accounts.NormalizeEmail(in.Email)) {
		return
	}
	defer func() { <-a.hashes }()
	if err := a.accounts.RequestReset(r.Context(), in.Email); err != nil {
		a.accountError(w, r, err)
		return
	}
	w.WriteHeader(202)
}

func (a *api) confirmReset(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token, Password string }
	if !readBody(w, r, &in) || !a.admit(w, r) {
		return
	}
	defer func() { <-a.hashes }()
	if err := a.accounts.ConfirmReset(r.Context(), in.Token, in.Password); err != nil {
		a.accountError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

// verify is opened from the emailed link; it signs the user in and redirects.
func (a *api) verify(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	token, err := a.accounts.Verify(r.Context(), r.URL.Query().Get("token"))
	switch {
	case err == nil:
		http.SetCookie(w, a.cookie(token, int(auth.SessionLifetime.Seconds())))
		http.Redirect(w, r, "/?verified=1", http.StatusSeeOther)
	case errors.Is(err, accounts.ErrLinkInvalid), errors.Is(err, accounts.ErrSuspended):
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
	default:
		slog.Error("Email verification failed", "error", err, "request_id", middleware.GetReqID(r.Context()))
		http.Redirect(w, r, "/?auth_error=auth_failed", http.StatusSeeOther)
	}
}

func (a *api) binding(value string, age int) *http.Cookie {
	return &http.Cookie{Name: bindingCookie, Value: value, Path: "/api/auth/google", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode, MaxAge: age}
}

func (a *api) googleStart(w http.ResponseWriter, r *http.Request) {
	target, binding, err := a.accounts.BeginGoogle(r.Context(), r.URL.Query().Get("accept") == "1")
	if errors.Is(err, accounts.ErrFailed) {
		http.Redirect(w, r, "/?auth_error=google_unavailable", http.StatusSeeOther)
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	http.SetCookie(w, a.binding(binding, 600))
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (a *api) googleCallback(w http.ResponseWriter, r *http.Request) {
	binding := ""
	if c, err := r.Cookie(bindingCookie); err == nil {
		binding = c.Value
	}
	http.SetCookie(w, a.binding("", -1))
	w.Header().Set("Referrer-Policy", "no-referrer")
	token, linked, err := a.accounts.CompleteGoogle(r.Context(), r.URL.Query(), binding)
	if err != nil {
		code := accounts.ErrFailed
		for _, known := range []error{accounts.ErrDenied, accounts.ErrDisabled, accounts.ErrSuspended, accounts.ErrEmailInUse, accounts.ErrPolicies, accounts.ErrSignupClosed,
			accounts.ErrGoogleEmailMismatch, accounts.ErrGoogleInUse, accounts.ErrGoogleLinked} {
			if errors.Is(err, known) {
				code = known
			}
		}
		if code == accounts.ErrFailed {
			slog.Warn("Google sign-in failed", "error", err, "linking", linked, "request_id", middleware.GetReqID(r.Context()))
		}
		param := "auth_error"
		if linked {
			param = "account_error"
		}
		http.Redirect(w, r, "/?"+param+"="+url.QueryEscape(code.Error()), http.StatusSeeOther)
		return
	}
	if linked {
		http.Redirect(w, r, "/?account=google_linked", http.StatusSeeOther)
		return
	}
	http.SetCookie(w, a.cookie(token, int(auth.SessionLifetime.Seconds())))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *api) account(w http.ResponseWriter, r *http.Request) {
	data, err := a.accounts.Account(r.Context(), actor(r).UserID)
	if err != nil {
		internal(w, r, err)
		return
	}
	respond(w, 200, data)
}

func (a *api) renameAccount(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name string }
	if !readBody(w, r, &in) {
		return
	}
	if err := a.accounts.Rename(r.Context(), actor(r).UserID, in.Name); err != nil {
		a.accountError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (a *api) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct{ Current, Password string }
	if !readBody(w, r, &in) || !a.admit(w, r, "user:"+actor(r).UserID) {
		return
	}
	defer func() { <-a.hashes }()
	token, err := a.accounts.ChangePassword(r.Context(), actor(r).UserID, actor(r).WorkspaceID, in.Current, in.Password)
	if err != nil {
		a.accountError(w, r, err)
		return
	}
	http.SetCookie(w, a.cookie(token, int(auth.SessionLifetime.Seconds())))
	w.WriteHeader(204)
}

func (a *api) deleteAccount(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password, Confirm string }
	if !readBody(w, r, &in) || !a.admit(w, r, "user:"+actor(r).UserID) {
		return
	}
	defer func() { <-a.hashes }()
	if err := a.accounts.Delete(r.Context(), actor(r).UserID, in.Password, strings.TrimSpace(in.Confirm)); err != nil {
		a.accountError(w, r, err)
		return
	}
	http.SetCookie(w, a.cookie("", -1))
	w.WriteHeader(204)
}

// linkGoogle starts linking Google to the signed-in account. It is a POST so
// that only the account's own pages can start it; the page then navigates to
// the returned URL, and the binding cookie ties the callback to this browser.
func (a *api) linkGoogle(w http.ResponseWriter, r *http.Request) {
	if !a.admit(w, r, "user:"+actor(r).UserID) {
		return
	}
	<-a.hashes
	target, binding, err := a.accounts.BeginGoogleLink(r.Context(), actor(r).UserID)
	if errors.Is(err, accounts.ErrFailed) {
		problem(w, 503, "google_unavailable")
		return
	}
	if err != nil {
		a.accountError(w, r, err)
		return
	}
	http.SetCookie(w, a.binding(binding, 600))
	respond(w, 200, map[string]string{"url": target})
}

func (a *api) unlinkGoogle(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !readBody(w, r, &in) || !a.admit(w, r, "user:"+actor(r).UserID) {
		return
	}
	defer func() { <-a.hashes }()
	if err := a.accounts.UnlinkGoogle(r.Context(), actor(r).UserID, in.Password); err != nil {
		a.accountError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (a *api) requestEmailChange(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Password string }
	if !readBody(w, r, &in) || !a.admit(w, r, "user:"+actor(r).UserID) {
		return
	}
	defer func() { <-a.hashes }()
	if err := a.accounts.RequestEmailChange(r.Context(), actor(r).UserID, in.Password, in.Email); err != nil {
		a.accountError(w, r, err)
		return
	}
	// The same answer whether or not the address belongs to another account.
	w.WriteHeader(202)
}

// confirmEmailChange is opened from the link sent to the new address.
func (a *api) confirmEmailChange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	err := a.accounts.ConfirmEmailChange(r.Context(), r.URL.Query().Get("token"))
	switch {
	case err == nil:
		http.Redirect(w, r, "/?account=email_changed", http.StatusSeeOther)
	case errors.Is(err, accounts.ErrLinkInvalid), errors.Is(err, accounts.ErrEmailInUse):
		http.Redirect(w, r, "/?account_error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
	default:
		slog.Error("Email change failed", "error", err, "request_id", middleware.GetReqID(r.Context()))
		http.Redirect(w, r, "/?account_error=auth_failed", http.StatusSeeOther)
	}
}
