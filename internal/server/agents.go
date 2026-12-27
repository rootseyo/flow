package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/install"
	"github.com/go-chi/chi/v5"
)

type agentOptions struct {
	master      *agent.Master
	downloadDir string
}

func WithAgents(master *agent.Master) Option {
	return func(a *api) { a.agents.master = master }
}

func WithAgentDownloads(dir string) Option {
	return func(a *api) { a.agents.downloadDir = dir }
}

func (a *api) registerAgents(r chi.Router) {
	master := a.agents.master
	if master != nil && master.Mode() != "disabled" {
		for _, path := range []string{"/claim", "/complete", "/heartbeat", "/progress", "/enroll"} {
			r.Post(agent.Prefix+path, master.ServeHTTP)
		}
		// The install scripts hold no secrets; they download the binary with
		// the agent's own credentials.
		for _, script := range []string{"install.sh", "install.ps1"} {
			r.Get(agent.Prefix+"/"+script, func(w http.ResponseWriter, r *http.Request) {
				data, err := install.Scripts.ReadFile(script)
				if err != nil {
					internal(w, r, err)
					return
				}
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache")
				_, _ = w.Write(data)
			})
		}
		r.Get(agent.Prefix+"/download/{file}", func(w http.ResponseWriter, r *http.Request) {
			ok, err := master.Authorized(r)
			if err != nil {
				internal(w, r, err)
				return
			}
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			a.serveAgentFile(w, r)
		})
	}

	r.With(a.signedIn).Get("/api/v1/agents", func(w http.ResponseWriter, r *http.Request) {
		items, mode := []agent.Status{}, "disabled"
		if master != nil {
			var err error
			items, err = master.List(r.Context(), actor(r).WorkspaceID)
			if err != nil {
				internal(w, r, err)
				return
			}
			mode = master.Mode()
		}
		var downloads []agentDownload
		for _, os := range []string{"windows", "linux", "darwin"} {
			for _, arch := range []string{"amd64", "arm64"} {
				if a.agentFileExists(agentFilename(os, arch)) {
					downloads = append(downloads, agentDownload{os, arch})
				}
			}
		}
		if downloads == nil {
			downloads = []agentDownload{}
		}
		premium := map[string]bool{"required": master != nil && master.PremiumOnly, "active": true}
		if master != nil {
			ok, err := master.Premium(r.Context(), actor(r).WorkspaceID)
			if err != nil {
				internal(w, r, err)
				return
			}
			premium["active"] = ok
		}
		respond(w, 200, map[string]any{
			"mode": mode, "items": items, "downloads": downloads, "premium": premium,
			"checksums": a.agentFileExists("SHA256SUMS"),
		})
	})

	r.With(a.signedIn, func(next http.Handler) http.Handler {
		return http.HandlerFunc(requireRole(administrators, next.ServeHTTP))
	}).Group(func(r chi.Router) {
		r.Post("/api/v1/agents", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 403, "agent_enrollment_disabled")
				return
			}
			var in struct {
				Name      string   `json:"name"`
				TokenHash string   `json:"tokenHash"`
				CodeHash  string   `json:"codeHash"`
				Tasks     []string `json:"tasks"`
				Labels    []string `json:"labels"`
			}
			if !readBody(w, r, &in) {
				return
			}
			who := actor(r)
			err := master.Register(r.Context(), who.WorkspaceID, who.UserID, agent.Registration{
				Name: in.Name, TokenHash: in.TokenHash, CodeHash: in.CodeHash, Tasks: in.Tasks, Labels: in.Labels,
			})
			a.agentMutation(w, r, err)
		})
		r.Post("/api/v1/agents/{name}/enrollment", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 403, "agent_enrollment_disabled")
				return
			}
			var in struct {
				CodeHash string `json:"codeHash"`
			}
			if !readBody(w, r, &in) {
				return
			}
			who := actor(r)
			a.agentMutation(w, r, master.Reissue(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "name"), in.CodeHash))
		})
		r.Put("/api/v1/agents/{name}/labels", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 403, "agent_enrollment_disabled")
				return
			}
			var in struct {
				Labels []string `json:"labels"`
			}
			if !readBody(w, r, &in) {
				return
			}
			who := actor(r)
			a.agentMutation(w, r, master.SetLabels(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "name"), in.Labels))
		})
		r.Put("/api/v1/agents/{name}/tasks", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 403, "agent_enrollment_disabled")
				return
			}
			var in struct {
				Tasks []string `json:"tasks"`
			}
			if !readBody(w, r, &in) {
				return
			}
			who := actor(r)
			a.agentMutation(w, r, master.SetTasks(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "name"), in.Tasks))
		})
		r.Post("/api/v1/agents/{name}/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 404, "agent_not_found")
				return
			}
			who := actor(r)
			a.agentMutation(w, r, master.Cancel(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "name"), chi.URLParam(r, "id")))
		})
		r.Get("/api/v1/agents/{name}/runs", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 404, "agent_not_found")
				return
			}
			runs, err := master.Runs(r.Context(), actor(r).WorkspaceID, chi.URLParam(r, "name"))
			if err != nil {
				a.agentMutation(w, r, err)
				return
			}
			respond(w, 200, map[string]any{"items": runs})
		})
		r.Post("/api/v1/agents/{name}/runs", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 404, "agent_not_found")
				return
			}
			var in struct {
				Approval approval.Approval `json:"approval"`
			}
			if !readBody(w, r, &in) {
				return
			}
			who := actor(r)
			// The browser signed for the origin it is on; agents check the
			// approval against their own master URL.
			id, err := master.RunCommand(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "name"), "https://"+r.Host, in.Approval)
			if err != nil {
				a.agentMutation(w, r, err)
				return
			}
			respond(w, 202, map[string]string{"id": id})
		})
		r.Get("/api/v1/agents/signers", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				respond(w, 200, map[string]any{"items": []agent.Signer{}})
				return
			}
			who := actor(r)
			items, err := master.Signers(r.Context(), who.WorkspaceID, who.UserID)
			if err != nil {
				internal(w, r, err)
				return
			}
			respond(w, 200, map[string]any{"items": items})
		})
		r.Post("/api/v1/agents/signers", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 403, "agent_enrollment_disabled")
				return
			}
			var in struct {
				Name         string `json:"name"`
				CredentialID string `json:"credentialId"`
				PublicKey    string `json:"publicKey"`
			}
			if !readBody(w, r, &in) {
				return
			}
			who := actor(r)
			a.agentMutation(w, r, master.AddSigner(r.Context(), who.WorkspaceID, who.UserID, in.Name, in.CredentialID, in.PublicKey))
		})
		r.Delete("/api/v1/agents/signers/{id}", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 404, "agent_not_found")
				return
			}
			who := actor(r)
			a.agentMutation(w, r, master.RemoveSigner(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "id")))
		})
		r.Delete("/api/v1/agents/{name}", func(w http.ResponseWriter, r *http.Request) {
			if master == nil {
				problem(w, 403, "agent_enrollment_disabled")
				return
			}
			who := actor(r)
			err := master.Revoke(r.Context(), who.WorkspaceID, who.UserID, chi.URLParam(r, "name"))
			a.agentMutation(w, r, err)
		})
	})

	r.With(a.signedIn).Get("/api/v1/agents/downloads/{file}", a.serveAgentFile)
}

func (a *api) serveAgentFile(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "file")
	if !allowedAgentFile(name) || !a.agentFileExists(name) {
		problem(w, 404, "agent_download_unavailable")
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, filepath.Join(a.agents.downloadDir, name))
}

type agentDownload struct {
	Platform     string `json:"platform"`
	Architecture string `json:"architecture"`
}

func agentFilename(os, arch string) string {
	name := "brightflow-agent-" + os + "-" + arch
	if os == "windows" {
		name += ".exe"
	}
	return name
}

func allowedAgentFile(name string) bool {
	if name == "SHA256SUMS" {
		return true
	}
	for _, os := range []string{"linux", "darwin", "windows"} {
		if slices.Contains([]string{agentFilename(os, "amd64"), agentFilename(os, "arm64")}, name) {
			return true
		}
	}
	return false
}

func (a *api) agentFileExists(name string) bool {
	if a.agents.downloadDir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(a.agents.downloadDir, name))
	return err == nil && info.Mode().IsRegular()
}

func (a *api) agentMutation(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		w.WriteHeader(204)
	case errors.Is(err, agent.ErrInvalid):
		problem(w, 422, "invalid_agent")
	case errors.Is(err, agent.ErrConflict):
		problem(w, 409, "agent_registration_conflict")
	case errors.Is(err, agent.ErrDisabled):
		problem(w, 403, "agent_enrollment_disabled")
	case errors.Is(err, agent.ErrNotFound):
		problem(w, 404, "agent_not_found")
	case errors.Is(err, agent.ErrCommandsUnavailable):
		problem(w, 409, "agent_commands_unavailable")
	case errors.Is(err, agent.ErrApproval):
		problem(w, 422, "agent_approval_invalid")
	case errors.Is(err, agent.ErrApprovalUsed):
		problem(w, 409, "agent_approval_used")
	case errors.Is(err, agent.ErrPremiumRequired):
		problem(w, 403, "premium_required")
	default:
		internal(w, r, err)
	}
}
