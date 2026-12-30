package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/BrightNetworks-kr/B-Flow/internal/aiagent"
	"github.com/BrightNetworks-kr/B-Flow/internal/approvals"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/accounts"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
)

type api struct {
	agents agentOptions
	store  *auth.Store
	secure bool
	limits limiter
	hashes chan struct{}
	// accounts serves sign-up, verification, password reset, Google sign-in and
	// account settings. Without it only password sign-in to existing accounts works.
	accounts *accounts.Service
	// ipHeader names a header holding the client address set by the reverse proxy
	// (for example CF-Connecting-IP); it is trusted only from proxies, which
	// are loopback peers unless WithTrustedProxies widens them.
	ipHeader string
	proxies  []netip.Prefix
	// usage limits reported by /api/v1/workspace/usage (ADR 0017); enforced by the services.
	usage quota.Limits
	// hsts is the Strict-Transport-Security value; empty sends none.
	hsts   string
	hosted bool
	// hooks receives webhook triggers (ADR 0026); nil turns them off.
	hooks *hookReceiver
	// ai serves AI agents (ADR 0028); nil without a credential key.
	ai *aiagent.Service
	// approvals serves approval steps (ADR 0029).
	approvals *approvals.Service
}

// Option configures optional server features.
type Option func(*api)

// WithLimits reports the installation's per-workspace usage limits.
func WithLimits(limits quota.Limits) Option { return func(a *api) { a.usage = limits } }

// WithHosted marks the server as a hosted SaaS installation (disables self-hosted-only UI).
func WithHosted(hosted bool) Option { return func(a *api) { a.hosted = hosted } }

// WithHSTS sends Strict-Transport-Security with maxAge on every response.
// Zero sends no header, which keeps plain-HTTP development working.
func WithHSTS(maxAge time.Duration) Option {
	return func(a *api) {
		if seconds := int64(maxAge.Seconds()); seconds > 0 {
			a.hsts = "max-age=" + strconv.FormatInt(seconds, 10)
		}
	}
}

// DefaultHSTS is the max-age used when the public URL is https.
const DefaultHSTS = 365 * 24 * time.Hour

// HSTSFromEnvironment picks the HSTS max-age. value is
// BRIGHTFLOW_HSTS_MAX_AGE in seconds, where 0 turns the header off; when it is
// empty the header is sent only if publicURL is https (hosted operation) and
// never for a local http address.
func HSTSFromEnvironment(publicURL, value string) (time.Duration, error) {
	if value == "" {
		if strings.HasPrefix(strings.ToLower(publicURL), "https://") {
			return DefaultHSTS, nil
		}
		return 0, nil
	}
	seconds, err := strconv.ParseInt(value, 10, 64)
	if err != nil || seconds < 0 || seconds > 2*365*24*3600 {
		return 0, errors.New("invalid BRIGHTFLOW_HSTS_MAX_AGE")
	}
	return time.Duration(seconds) * time.Second, nil
}

// WithWebhooks receives webhook triggers on the main listener.
func WithWebhooks(service *webhook.Service) Option {
	return func(a *api) { a.hooks = newHookReceiver(service) }
}

func WithAccounts(service *accounts.Service) Option { return func(a *api) { a.accounts = service } }

// WithClientIPHeader trusts header for the client address on requests from a
// loopback reverse proxy, so per-client limits work behind nginx.
func WithClientIPHeader(header string) Option { return func(a *api) { a.ipHeader = header } }

// WithTrustedProxies sets the peer networks whose client address header is
// trusted. In a container the reverse proxy on the host connects from the
// container network's gateway, not from loopback.
func WithTrustedProxies(networks []netip.Prefix) Option {
	return func(a *api) { a.proxies = networks }
}

// ParseTrustedProxies reads a comma-separated list of CIDR networks.
func ParseTrustedProxies(value string) ([]netip.Prefix, error) {
	var networks []netip.Prefix
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		network, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy network %q", item)
		}
		networks = append(networks, network.Masked())
	}
	return networks, nil
}

func (a *api) trustedProxy(peer netip.Addr) bool {
	peer = peer.Unmap()
	if peer.IsLoopback() {
		return true
	}
	for _, network := range a.proxies {
		if network.Contains(peer) {
			return true
		}
	}
	return false
}

func New(store *auth.Store, assets fs.FS, secure bool, jira *connection.Service, workflows *workflow.Service, events *polling.Manager, options ...Option) http.Handler {
	a := &api{store: store, secure: secure, limits: limiter{clients: make(map[string]bucket)}, hashes: make(chan struct{}, 4)}
	for _, option := range options {
		option(a)
	}
	r := router(store.DB, a.hsts)
	a.registerAgents(r)
	a.registerAI(r)
	a.registerApprovals(r)
	if a.hooks != nil {
		r.Post(webhook.PathPrefix+"{token}", a.hooks.receive)
	}
	r.Post("/api/v1/auth/login", a.login)
	r.Post("/api/v1/auth/login/code", a.loginCode)
	r.Get("/api/v1/auth/me", a.me)
	r.Post("/api/v1/auth/logout", a.logout)
	a.registerAccounts(r)
	a.registerMembers(r)
	a.registerConnections(r, jira)
	a.registerWorkflows(r, workflows)
	a.registerIntegration(r, jira, events)
	a.registerSystem(r, system.New(store.DB, events != nil && events.PollingEnabled()))
	files := http.FileServerFS(assets)
	r.Get("/", files.ServeHTTP)
	spa := func(w http.ResponseWriter, r *http.Request) {
		f, err := assets.Open("index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		rs, ok := f.(io.ReadSeeker)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		http.ServeContent(w, r, "index.html", time.Time{}, rs)
	}
	for _, p := range []string{"/workflows", "/workflows/{id}", "/executions", "/executions/{id}", "/events", "/approvals", "/agents", "/system", "/usage", "/members", "/connections", "/account"} {
		r.Get(p, spa)
	}
	r.Get("/assets/*", files.ServeHTTP)
	for _, file := range []string{"/legal.css", "/favicon.ico", "/icon.svg", "/icon-192.png", "/icon-512.png", "/apple-touch-icon.png", "/manifest.webmanifest", "/og-image.png", "/robots.txt", "/sitemap.xml"} {
		r.Get(file, files.ServeHTTP)
	}
	// Policy pages are static documents linked from sign-up (BRIGHTFLOW_TERMS_URL, BRIGHTFLOW_PRIVACY_URL).
	// The /atlassian pages are registered with BrightFlow's app in the Atlassian developer console.
	for path, file := range map[string]string{
		"/terms": "terms.html", "/privacy": "privacy.html",
		"/atlassian/terms": "atlassian-terms.en.html", "/atlassian/privacy": "atlassian-privacy.en.html",
		"/atlassian/ko/terms": "atlassian-terms.ko.html", "/atlassian/ko/privacy": "atlassian-privacy.ko.html",
	} {
		r.Get(path, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, assets, file) })
	}
	return r
}

// Health serves only the liveness and readiness probes (worker and poller roles).
func Health(pool *pgxpool.Pool) *chi.Mux { return router(pool, "") }

func router(pool *pgxpool.Pool, hsts string) *chi.Mux {
	r := chi.NewRouter()
	origins := http.NewCrossOriginProtection()
	// Webhooks are authenticated by the secret in their URL, never by a cookie.
	origins.AddInsecureBypassPattern("POST " + webhook.PathPrefix + "{token}")
	r.Use(middleware.RequestID, middleware.Recoverer, headers(hsts), origins.Handler)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if pool.Ping(ctx) != nil {
			problem(w, 503, "database_unavailable")
			return
		}
		w.WriteHeader(200)
	})
	return r
}

// headers sets the security headers; hsts is the Strict-Transport-Security
// value, empty for none.
func headers(hsts string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			if hsts != "" {
				h.Set("Strict-Transport-Security", hsts)
			}
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'")
			h.Set("Cache-Control", "no-store")
			h.Set("X-Request-ID", middleware.GetReqID(r.Context()))
			next.ServeHTTP(w, r)
		})
	}
}
func respond(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// exceeded answers a request refused by a usage limit.
func exceeded(w http.ResponseWriter, err error) bool {
	var limit quota.Exceeded
	if !errors.As(err, &limit) {
		return false
	}
	problem(w, 403, limit.Code)
	return true
}
func problem(w http.ResponseWriter, code int, msg string) {
	respond(w, code, map[string]string{"error": msg})
}
func internal(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("Database operation failed", "request_id", middleware.GetReqID(r.Context()), "path", r.URL.Path, "error_type", fmt.Sprintf("%T", err))
	problem(w, 500, "internal_error")
}
func readBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	return readJSON(w, r, dst, 8192)
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		problem(w, 415, "json_required")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil || dec.Decode(new(any)) != io.EOF {
		problem(w, 400, "invalid_json")
		return false
	}
	return true
}

// clientIP is the peer address, or the proxy-supplied header for loopback peers.
func (a *api) clientIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	if a.ipHeader != "" {
		if peer, err := netip.ParseAddr(ip); err == nil && a.trustedProxy(peer) {
			if forwarded, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get(a.ipHeader))); err == nil {
				return forwarded.Unmap().String()
			}
		}
	}
	return ip
}

// admit applies the per-client limit (and, when given, per-account keys such as
// "login:<address>") and reserves one of the password-hashing slots.
func (a *api) admit(w http.ResponseWriter, r *http.Request, keys ...string) bool {
	now := time.Now()
	for _, key := range append([]string{a.clientIP(r)}, keys...) {
		if !a.limits.allow(key, now) {
			w.Header().Set("Retry-After", "60")
			problem(w, 429, "try_later")
			return false
		}
	}
	select {
	case a.hashes <- struct{}{}:
		return true
	default:
		problem(w, 429, "try_later")
		return false
	}
}

const cookieName = "brightflow_session"

func (a *api) cookie(value string, age int) *http.Cookie {
	return &http.Cookie{Name: cookieName, Value: value, Path: "/", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode, MaxAge: age}
}

// loginCode finishes a password sign-in with the emailed code.
func (a *api) loginCode(w http.ResponseWriter, r *http.Request) {
	var input struct{ Challenge, Code string }
	if !readBody(w, r, &input) {
		return
	}
	if a.accounts == nil || len(input.Challenge) > 128 {
		problem(w, 401, "login_code_expired")
		return
	}
	// No per-client limit: the challenge cannot be guessed and allows only
	// five wrong codes.
	token, err := a.accounts.VerifyLoginCode(r.Context(), input.Challenge, strings.TrimSpace(input.Code))
	switch {
	case errors.Is(err, accounts.ErrLoginCode):
		problem(w, 401, "login_code_invalid")
		return
	case errors.Is(err, accounts.ErrLoginCodeExpired):
		problem(w, 401, "login_code_expired")
		return
	case errors.Is(err, accounts.ErrSuspended):
		problem(w, 403, "workspace_suspended")
		return
	case err != nil:
		internal(w, r, err)
		return
	}
	http.SetCookie(w, a.cookie(token, int(auth.SessionLifetime.Seconds())))
	w.WriteHeader(204)
}

func (a *api) login(w http.ResponseWriter, r *http.Request) {
	var input struct{ Email, Password string }
	if !readBody(w, r, &input) {
		return
	}
	if len(input.Email) > 254 || len(input.Password) > 256 {
		problem(w, 401, "invalid_credentials")
		return
	}
	if !a.admit(w, r, "login:"+strings.ToLower(strings.TrimSpace(input.Email))) {
		return
	}
	defer func() { <-a.hashes }()
	email := strings.ToLower(strings.TrimSpace(input.Email))
	user, workspace, err := a.store.Authenticate(r.Context(), email, input.Password)
	var homeless auth.NoWorkspace
	if errors.As(err, &homeless) && a.accounts != nil {
		// A verified account without a workspace gets one after signing in.
		user, err = homeless.UserID, nil
	}
	switch {
	case errors.Is(err, auth.ErrDenied):
		problem(w, 401, "invalid_credentials")
		return
	case errors.Is(err, auth.ErrDisabled):
		problem(w, 403, "account_disabled")
		return
	case errors.As(err, &homeless):
		problem(w, 401, "invalid_credentials")
		return
	case errors.Is(err, auth.ErrSuspended):
		problem(w, 403, "workspace_suspended")
		return
	case errors.Is(err, auth.ErrUnverified):
		problem(w, 403, "email_not_verified")
		return
	case err != nil:
		internal(w, r, err)
		return
	}
	if a.accounts != nil && a.accounts.LoginCodeRequired() {
		// Second step: a code emailed to the account.
		challenge, err := a.accounts.StartLoginCode(r.Context(), user, workspace, email)
		switch {
		case errors.Is(err, accounts.ErrLoginCodeLimit):
			w.Header().Set("Retry-After", "900")
			problem(w, 429, "login_code_limit")
		case errors.Is(err, accounts.ErrMailUnavailable):
			problem(w, 503, "mail_unavailable")
		case err != nil:
			internal(w, r, err)
		default:
			respond(w, 202, map[string]string{"verification": "email", "challenge": challenge})
		}
		return
	}
	var token string
	if workspace == "" {
		token, err = a.accounts.StartWithoutWorkspace(r.Context(), user)
	} else {
		token, err = a.store.StartSession(r.Context(), dbsql.New(a.store.DB), user, workspace)
	}
	switch {
	case errors.Is(err, accounts.ErrSuspended):
		problem(w, 403, "workspace_suspended")
		return
	case err != nil:
		internal(w, r, err)
		return
	}
	http.SetCookie(w, a.cookie(token, int(auth.SessionLifetime.Seconds())))
	w.WriteHeader(204)
}
func (a *api) identity(r *http.Request) (auth.Identity, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return auth.Identity{}, auth.ErrDenied
	}
	return a.store.Me(r.Context(), c.Value)
}
func (a *api) me(w http.ResponseWriter, r *http.Request) {
	id, err := a.identity(r)
	if errors.Is(err, auth.ErrDenied) {
		problem(w, 401, "sign_in_required")
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	// policiesPending tells the UI to show the consent screen; every other
	// signed-in API answers policies_acceptance_required until it is accepted.
	respond(w, 200, struct {
		auth.Identity
		PoliciesPending bool `json:"policiesPending"`
		SelfHosted      bool `json:"selfHosted"`
	}{id, a.accounts.PoliciesPending(id), !a.hosted})
}
func (a *api) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		if err := a.store.Logout(r.Context(), c.Value); err != nil {
			internal(w, r, err)
			return
		}
	}
	http.SetCookie(w, a.cookie("", -1))
	w.WriteHeader(204)
}
