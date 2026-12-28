package server

import (
	"net/http"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
)

// workspacePolicies are the workspace's rules for its members (ADR 0030).
type workspacePolicies struct {
	AgentTasksAdminOnly bool `json:"agentTasksAdminOnly"`
}

func (a *api) policies(w http.ResponseWriter, r *http.Request) {
	adminOnly, err := dbsql.New(a.store.DB).AgentTasksAdminOnly(r.Context(), actor(r).WorkspaceID)
	if err != nil {
		internal(w, r, err)
		return
	}
	respond(w, 200, workspacePolicies{AgentTasksAdminOnly: adminOnly})
}

func (a *api) setPolicies(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AgentTasksAdminOnly *bool `json:"agentTasksAdminOnly"`
	}
	if !readJSON(w, r, &body, 1024) {
		return
	}
	if body.AgentTasksAdminOnly == nil {
		problem(w, 400, "invalid_json")
		return
	}
	who := actor(r)
	err := pgx.BeginFunc(r.Context(), a.store.DB, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		changed, err := q.SetAgentTasksAdminOnly(r.Context(), dbsql.SetAgentTasksAdminOnlyParams{ID: who.WorkspaceID, AgentTasksAdminOnly: *body.AgentTasksAdminOnly})
		if err != nil || changed == 0 {
			return err
		}
		action := "policy.agent_tasks_admin_only_off"
		if *body.AgentTasksAdminOnly {
			action = "policy.agent_tasks_admin_only_on"
		}
		return q.AuditResource(r.Context(), dbsql.AuditResourceParams{
			WorkspaceID: who.WorkspaceID, ActorID: auth.UUID(who.UserID), Action: action, ResourceID: auth.UUID(who.WorkspaceID),
		})
	})
	if err != nil {
		internal(w, r, err)
		return
	}
	a.policies(w, r)
}
