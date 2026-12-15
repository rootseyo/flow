package server

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// maxHookBody keeps the event within the 64 KiB execution input limit.
	maxHookBody = 48 << 10
	// hooksPerMinute limits requests per webhook URL.
	hooksPerMinute = 120
	maxHookFields  = 32
)

// Headers never passed to the workflow: credentials and proxy details.
var hiddenHeaders = []string{"authorization", "proxy-authorization", "cookie", "x-forwarded-", "x-real-ip", "cf-", "forwarded", "true-client-ip"}

type hookReceiver struct {
	service *webhook.Service
	limits  limiter
}

func newHookReceiver(service *webhook.Service) *hookReceiver {
	return &hookReceiver{service: service, limits: limiter{clients: make(map[string]bucket), max: hooksPerMinute}}
}

// WebhookHandler serves only webhook requests and health probes, for a
// separate public listener (BRIGHTFLOW_WEBHOOK_ADDR) when the UI stays internal.
func WebhookHandler(pool *pgxpool.Pool, service *webhook.Service, hsts time.Duration) http.Handler {
	value := ""
	if seconds := int64(hsts.Seconds()); seconds > 0 {
		value = "max-age=" + strconv.FormatInt(seconds, 10)
	}
	r := router(pool, value)
	r.Post(webhook.PathPrefix+"{token}", newHookReceiver(service).receive)
	return r
}

func (h *hookReceiver) receive(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	// Tokens are 32 random bytes in unpadded base64url.
	if len(token) != 43 || strings.Trim(token, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		problem(w, 404, "webhook_not_found")
		return
	}
	// Limit per URL, keyed by a prefix of the token's hash so the token is not kept in memory.
	if !h.limits.allow("hook:"+string(webhook.Hash(token)[:12]), time.Now()) {
		w.Header().Set("Retry-After", "60")
		problem(w, 429, "rate_limited")
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" && !strings.HasSuffix(media, "+json") {
		problem(w, 415, "json_required")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHookBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			problem(w, 413, "webhook_payload_too_large")
			return
		}
		problem(w, 400, "invalid_json")
		return
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		body = []byte("null")
	}
	if !json.Valid(body) {
		problem(w, 400, "invalid_json")
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) > 128 || strings.IndexFunc(key, func(c rune) bool { return c < 0x21 || c > 0x7e }) >= 0 {
		problem(w, 400, "invalid_idempotency_key")
		return
	}
	headers := map[string]string{}
	for name, values := range r.Header {
		name = strings.ToLower(name)
		if len(headers) >= maxHookFields || len(values) == 0 || hidden(name) {
			continue
		}
		headers[name] = values[0]
	}
	query := map[string]string{}
	for name, values := range r.URL.Query() {
		if len(query) >= maxHookFields || len(values) == 0 {
			continue
		}
		query[name] = values[0]
	}
	result, err := h.service.Receive(r.Context(), token, webhook.Request{Body: body, Headers: headers, Query: query, IdempotencyKey: key})
	switch {
	case errors.Is(err, webhook.ErrNotFound):
		problem(w, 404, "webhook_not_found")
	case errors.Is(err, webhook.ErrTooLarge):
		problem(w, 413, "webhook_payload_too_large")
	case errors.As(err, new(quota.Exceeded)):
		problem(w, 429, quota.ExecutionLimit)
	case err != nil:
		internal(w, r, err)
	case result.Duplicate:
		respond(w, 200, result)
	default:
		respond(w, 202, result)
	}
}

func hidden(name string) bool {
	for _, prefix := range hiddenHeaders {
		if name == prefix || (strings.HasSuffix(prefix, "-") && strings.HasPrefix(name, prefix)) {
			return true
		}
	}
	return false
}
