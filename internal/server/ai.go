package server

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/ai"
	"github.com/BrightNetworks-kr/B-Flow/internal/aiagent"
	"github.com/go-chi/chi/v5"
)

// WithAIAgents serves the AI agent API (ADR 0028).
func WithAIAgents(service *aiagent.Service) Option {
	return func(a *api) { a.ai = service }
}

// Request bodies: the longest system prompt and test prompt with every
// character escaped, and room for the other fields.
const (
	aiAgentBody  = 6*ai.MaxSystem + 8192
	aiPromptBody = 6*ai.MaxPrompt + 8192
)

type aiProvider struct {
	ID        string   `json:"id"`
	Default   string   `json:"defaultModel"`
	Suggested []string `json:"suggestedModels"`
}

func (a *api) registerAI(r chi.Router) {
	service := a.ai
	enabled := func(w http.ResponseWriter) bool {
		if service == nil {
			problem(w, 403, "ai_agents_disabled")
			return false
		}
		return true
	}
	r.Group(func(r chi.Router) {
		r.Use(a.signedIn)
		r.Get("/api/v1/ai-agents", func(w http.ResponseWriter, r *http.Request) {
			providers := make([]aiProvider, 0, len(ai.Providers))
			for _, p := range ai.Providers {
				providers = append(providers, aiProvider{ID: p, Default: ai.Default[p], Suggested: ai.Suggested[p]})
			}
			items := []aiagent.Agent{}
			if service != nil {
				var err error
				if items, err = service.List(r.Context(), actor(r).WorkspaceID); err != nil {
					internal(w, r, err)
					return
				}
			}
			respond(w, 200, map[string]any{"enabled": service != nil, "providers": providers, "items": items})
		})
		r.Get("/api/v1/ai-agent-options", func(w http.ResponseWriter, r *http.Request) {
			items := []aiagent.Agent{}
			if service != nil {
				var err error
				if items, err = service.Options(r.Context(), actor(r).WorkspaceID); err != nil {
					internal(w, r, err)
					return
				}
			}
			type option struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Provider string `json:"provider"`
				Model    string `json:"model"`
			}
			out := make([]option, 0, len(items))
			for _, item := range items {
				out = append(out, option{item.ID, item.Name, item.Provider, item.Model})
			}
			respond(w, 200, map[string]any{"items": out})
		})
		r.With(validUUID("id", "ai_agent_not_found")).Get("/api/v1/ai-agents/{id}/calls", func(w http.ResponseWriter, r *http.Request) {
			if !enabled(w) {
				return
			}
			before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			calls, err := service.Calls(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"), before, limit)
			if a.aiError(w, r, err) {
				return
			}
			days, err := service.Daily(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"))
			if a.aiError(w, r, err) {
				return
			}
			respond(w, 200, map[string]any{"items": calls, "days": days})
		})
	})

	r.Group(func(r chi.Router) {
		r.Use(a.signedIn, func(next http.Handler) http.Handler {
			return http.HandlerFunc(requireRole(administrators, next.ServeHTTP))
		})
		r.Post("/api/v1/ai-agents", func(w http.ResponseWriter, r *http.Request) {
			var in aiagent.Input
			if !enabled(w) || !readJSON(w, r, &in, aiAgentBody) {
				return
			}
			who := actor(r)
			id, err := service.Create(r.Context(), who.WorkspaceID, who.UserID, in)
			if a.aiError(w, r, err) {
				return
			}
			respond(w, 201, map[string]string{"id": id})
		})
		r.Post("/api/v1/ai-agents/models", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				ID       string `json:"id"`
				Provider string `json:"provider"`
				APIKey   string `json:"apiKey"`
			}
			if !enabled(w) || !readBody(w, r, &in) {
				return
			}
			if in.ID != "" && !uuidPattern.MatchString(in.ID) {
				problem(w, 404, "ai_agent_not_found")
				return
			}
			models, err := service.Models(r.Context(), actor(r).WorkspaceID, in.ID, in.Provider, in.APIKey)
			if a.aiError(w, r, err) {
				return
			}
			respond(w, 200, map[string]any{"items": models})
		})
		r.Route("/api/v1/ai-agents/{id}", func(r chi.Router) {
			r.Use(validUUID("id", "ai_agent_not_found"))
			r.Put("/", func(w http.ResponseWriter, r *http.Request) {
				var in aiagent.Input
				if !enabled(w) || !readJSON(w, r, &in, aiAgentBody) {
					return
				}
				who := actor(r)
				if !a.aiError(w, r, service.Update(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "id"), in)) {
					w.WriteHeader(204)
				}
			})
			r.Delete("/", func(w http.ResponseWriter, r *http.Request) {
				if !enabled(w) {
					return
				}
				who := actor(r)
				if !a.aiError(w, r, service.Delete(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "id"))) {
					w.WriteHeader(204)
				}
			})
			// A test run is a real, billed request with the agent's key and model.
			r.Post("/test", func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Prompt    string `json:"prompt"`
					MaxTokens int    `json:"maxTokens"`
				}
				if !enabled(w) || !readJSON(w, r, &in, aiPromptBody) {
					return
				}
				// The answer may take longer than the server's write timeout, and
				// losing it would lose a billed request.
				_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(ai.DefaultTimeout + 10*time.Second))
				if in.Prompt == "" {
					in.Prompt = "Reply with the single word OK."
				}
				if in.MaxTokens <= 0 {
					in.MaxTokens = 1024
				}
				result, err := service.Run(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "id"), aiagent.Prompt{
					Prompt: in.Prompt, MaxTokens: in.MaxTokens, Source: "test",
				})
				var failure *ai.Error
				if errors.As(err, &failure) {
					respond(w, 200, map[string]any{"ok": false, "error": failure.Code})
					return
				}
				if a.aiError(w, r, err) {
					return
				}
				respond(w, 200, map[string]any{"ok": true, "result": result})
			})
		})
	})
}

func (a *api) aiError(w http.ResponseWriter, r *http.Request, err error) bool {
	var failure *ai.Error
	switch {
	case err == nil:
		return false
	case errors.Is(err, aiagent.ErrInvalid):
		problem(w, 422, aiagent.ErrInvalid.Error())
	case errors.Is(err, aiagent.ErrConflict):
		problem(w, 409, aiagent.ErrConflict.Error())
	case errors.Is(err, aiagent.ErrNotFound):
		problem(w, 404, aiagent.ErrNotFound.Error())
	case errors.Is(err, aiagent.ErrLimit):
		problem(w, 403, aiagent.ErrLimit.Error())
	case errors.As(err, &failure):
		problem(w, 502, failure.Code)
	default:
		internal(w, r, err)
	}
	return true
}
