// Package operator is the service-operator API used by the Bright admin
// console in hosted operation. It spans every workspace, returns no secrets,
// and is served on a separate listener that requires a bearer token.
package operator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound          = errors.New("not_found")
	ErrInvalid           = errors.New("invalid_request")
	ErrLastAdministrator = errors.New("last_administrator")
)

// ReportZone is the calendar used for daily sign-up counts (matches the admin dashboard).
var ReportZone = "Asia/Seoul"

var roles = []string{"Administrator", "Operator", "Editor", "Viewer"}

type Service struct {
	pool   *pgxpool.Pool
	health *system.Service
}

func New(pool *pgxpool.Pool, health *system.Service) *Service {
	return &Service{pool: pool, health: health}
}

type DailyCount struct {
	Day   string `json:"day"`
	Count int32  `json:"count"`
}

type Overview struct {
	Workspaces          int32            `json:"workspaces"`
	SuspendedWorkspaces int32            `json:"suspendedWorkspaces"`
	Users               int32            `json:"users"`
	DisabledUsers       int32            `json:"disabledUsers"`
	GoogleUsers         int32            `json:"googleUsers"`
	UnverifiedUsers     int32            `json:"unverifiedUsers"`
	ActiveUsers7d       int32            `json:"activeUsers7d"`
	Workflows           int32            `json:"workflows"`
	ActiveTriggers      int32            `json:"activeTriggers"`
	Executions24h       map[string]int32 `json:"executions24h"`
	Executions7d        map[string]int32 `json:"executions7d"`
	SignupsDaily        []DailyCount     `json:"signupsDaily"`
	Health              system.Health    `json:"health"`
}

func (s *Service) Overview(ctx context.Context) (Overview, error) {
	now := time.Now()
	q := dbsql.New(s.pool)
	row, err := q.OperatorOverview(ctx, ts(now.Add(-7*24*time.Hour)))
	if err != nil {
		return Overview{}, err
	}
	out := Overview{
		Workspaces: row.Workspaces, SuspendedWorkspaces: row.SuspendedWorkspaces, Users: row.Users,
		DisabledUsers: row.DisabledUsers, GoogleUsers: row.GoogleUsers, UnverifiedUsers: row.UnverifiedUsers, ActiveUsers7d: row.ActiveUsers,
		Workflows: row.Workflows, ActiveTriggers: row.ActiveTriggers,
	}
	if out.Executions24h, err = s.executions(ctx, "", now.Add(-24*time.Hour)); err != nil {
		return Overview{}, err
	}
	if out.Executions7d, err = s.executions(ctx, "", now.Add(-7*24*time.Hour)); err != nil {
		return Overview{}, err
	}
	if out.SignupsDaily, err = s.signups(ctx, now); err != nil {
		return Overview{}, err
	}
	out.Health, err = s.health.Health(ctx, "")
	return out, err
}

// signups returns sign-ups (new workspaces) for the last seven calendar days including today.
func (s *Service) signups(ctx context.Context, now time.Time) ([]DailyCount, error) {
	zone, err := time.LoadLocation(ReportZone)
	if err != nil {
		return nil, err
	}
	local := now.In(zone)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone).AddDate(0, 0, -6)
	rows, err := dbsql.New(s.pool).OperatorSignupsDaily(ctx, dbsql.OperatorSignupsDailyParams{Zone: ReportZone, Since: ts(start)})
	if err != nil {
		return nil, err
	}
	counts := map[string]int32{}
	for _, row := range rows {
		counts[row.Day] = row.Signups
	}
	days := make([]DailyCount, 0, 7)
	for i := range 7 {
		day := start.AddDate(0, 0, i).Format(time.DateOnly)
		days = append(days, DailyCount{Day: day, Count: counts[day]})
	}
	return days, nil
}

func (s *Service) executions(ctx context.Context, workspace string, since time.Time) (map[string]int32, error) {
	rows, err := dbsql.New(s.pool).OperatorExecutionCounts(ctx, dbsql.OperatorExecutionCountsParams{Since: ts(since), WorkspaceID: uuid(workspace)})
	if err != nil {
		return nil, err
	}
	out := map[string]int32{"queued": 0, "running": 0, "succeeded": 0, "failed": 0}
	for _, row := range rows {
		out[row.Status] = row.Executions
	}
	return out, nil
}

type WorkspaceSummary struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	CreatedAt       time.Time  `json:"createdAt"`
	CreatedVia      string     `json:"createdVia"`
	SuspendedAt     *time.Time `json:"suspendedAt,omitempty"`
	SuspendedReason string     `json:"suspendedReason,omitempty"`
	OwnerEmail      string     `json:"ownerEmail"`
	Members         int32      `json:"members"`
	Workflows       int32      `json:"workflows"`
	Executions7d    int32      `json:"executions7d"`
	Failed7d        int32      `json:"failed7d"`
	LastExecutionAt *time.Time `json:"lastExecutionAt,omitempty"`
}

type WorkspacePage struct {
	Items []WorkspaceSummary `json:"items"`
	Next  string             `json:"next,omitempty"`
}

type WorkspaceFilter struct {
	Query  string // matches the workspace name or a member email
	Status string // "", "active" or "suspended"
	Cursor string
}

const pageSize = 50

func (s *Service) Workspaces(ctx context.Context, filter WorkspaceFilter) (WorkspacePage, error) {
	params := dbsql.OperatorListWorkspacesParams{Since: ts(time.Now().Add(-7 * 24 * time.Hour))}
	if query := strings.TrimSpace(filter.Query); query != "" {
		if len(query) > 200 {
			return WorkspacePage{}, ErrInvalid
		}
		params.Pattern = pgtype.Text{String: "%" + likeEscape(query) + "%", Valid: true}
	}
	switch filter.Status {
	case "":
	case "active", "suspended":
		params.Suspended = pgtype.Bool{Bool: filter.Status == "suspended", Valid: true}
	default:
		return WorkspacePage{}, ErrInvalid
	}
	if filter.Cursor != "" {
		created, id, err := decodeCursor(filter.Cursor)
		if err != nil {
			return WorkspacePage{}, ErrInvalid
		}
		params.BeforeCreated, params.BeforeID = ts(created), uuid(id)
		if !params.BeforeID.Valid {
			return WorkspacePage{}, ErrInvalid
		}
	}
	rows, err := dbsql.New(s.pool).OperatorListWorkspaces(ctx, params)
	if err != nil {
		return WorkspacePage{}, err
	}
	page := WorkspacePage{Items: make([]WorkspaceSummary, 0, min(len(rows), pageSize))}
	for i, row := range rows {
		if i == pageSize {
			last := page.Items[pageSize-1]
			page.Next = encodeCursor(last.CreatedAt, last.ID)
			break
		}
		page.Items = append(page.Items, WorkspaceSummary{
			ID: row.ID, Name: row.Name, CreatedAt: row.CreatedAt.Time, CreatedVia: row.CreatedVia,
			SuspendedAt: optional(row.SuspendedAt), SuspendedReason: row.SuspendedReason, OwnerEmail: row.OwnerEmail,
			Members: row.Members, Workflows: row.Workflows, Executions7d: row.Executions, Failed7d: row.Failed,
			LastExecutionAt: optional(row.LastExecutionAt),
		})
	}
	return page, nil
}

type Member struct {
	UserID      string     `json:"userId"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Role        string     `json:"role"`
	Google      bool       `json:"google"`
	HasPassword bool       `json:"hasPassword"`
	Verified    bool       `json:"verified"`
	CreatedAt   time.Time  `json:"createdAt"`
	DisabledAt  *time.Time `json:"disabledAt,omitempty"`
	LastLoginAt *time.Time `json:"lastLoginAt,omitempty"`
}

type ConnectionSummary struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Connector     string     `json:"connector"`
	AuthType      string     `json:"authType"`
	Status        string     `json:"status"`
	LastSuccessAt *time.Time `json:"lastSuccessAt,omitempty"`
}

type Usage struct {
	Executions30d    map[string]int32 `json:"executions30d"`
	APIRequests30d   int64            `json:"apiRequests30d"`
	APIFailures30d   int64            `json:"apiFailures30d"`
	RateLimited30d   int64            `json:"rateLimited30d"`
	Workflows        int32            `json:"workflows"`
	PollingTriggers  int32            `json:"pollingTriggers"`
	ScheduleTriggers int32            `json:"scheduleTriggers"`
}

type WorkspaceDetail struct {
	ID              string              `json:"id"`
	Name            string              `json:"name"`
	Timezone        string              `json:"timezone"`
	CreatedAt       time.Time           `json:"createdAt"`
	CreatedVia      string              `json:"createdVia"`
	SuspendedAt     *time.Time          `json:"suspendedAt,omitempty"`
	SuspendedReason string              `json:"suspendedReason,omitempty"`
	Plan            string              `json:"plan"`
	Members         []Member            `json:"members"`
	Connections     []ConnectionSummary `json:"connections"`
	Usage           Usage               `json:"usage"`
	Health          system.Health       `json:"health"`
}

func (s *Service) Workspace(ctx context.Context, id string) (WorkspaceDetail, error) {
	workspace := uuid(id)
	if !workspace.Valid {
		return WorkspaceDetail{}, ErrNotFound
	}
	q := dbsql.New(s.pool)
	row, err := q.OperatorGetWorkspace(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkspaceDetail{}, ErrNotFound
	}
	if err != nil {
		return WorkspaceDetail{}, err
	}
	out := WorkspaceDetail{
		ID: row.ID, Name: row.Name, Timezone: row.Timezone, CreatedAt: row.CreatedAt.Time, CreatedVia: row.CreatedVia,
		SuspendedAt: optional(row.SuspendedAt), SuspendedReason: row.SuspendedReason, Plan: row.Plan,
		Members: []Member{}, Connections: []ConnectionSummary{},
	}
	members, err := q.OperatorMembers(ctx, id)
	if err != nil {
		return WorkspaceDetail{}, err
	}
	for _, m := range members {
		out.Members = append(out.Members, Member{
			UserID: m.ID, Email: m.Email, Name: m.Name, Role: m.Role, Google: m.Google, HasPassword: m.HasPassword, Verified: m.Verified, CreatedAt: m.CreatedAt.Time,
			DisabledAt: optional(m.DisabledAt), LastLoginAt: optional(m.LastLoginAt),
		})
	}
	connections, err := q.OperatorConnections(ctx, id)
	if err != nil {
		return WorkspaceDetail{}, err
	}
	for _, c := range connections {
		out.Connections = append(out.Connections, ConnectionSummary{
			ID: c.ID, Name: c.Name, Connector: c.Connector, AuthType: c.AuthType, Status: c.Status, LastSuccessAt: optional(c.LastSuccessAt),
		})
	}
	since := time.Now().Add(-30 * 24 * time.Hour)
	if out.Usage.Executions30d, err = s.executions(ctx, id, since); err != nil {
		return WorkspaceDetail{}, err
	}
	api, err := q.OperatorWorkspaceAPIUsage(ctx, dbsql.OperatorWorkspaceAPIUsageParams{WorkspaceID: id, Since: ts(since)})
	if err != nil {
		return WorkspaceDetail{}, err
	}
	out.Usage.APIRequests30d, out.Usage.APIFailures30d, out.Usage.RateLimited30d = api.Requests, api.Failures, api.RateLimited
	counts, err := q.OperatorWorkspaceCounts(ctx, id)
	if err != nil {
		return WorkspaceDetail{}, err
	}
	out.Usage.Workflows, out.Usage.PollingTriggers, out.Usage.ScheduleTriggers = counts.Workflows, counts.PollingTriggers, counts.ScheduleTriggers
	out.Health, err = s.health.Health(ctx, id)
	return out, err
}

// Suspend blocks sign-in, ends every session and stops polling and schedules for
// the workspace. Executions already queued still finish.
func (s *Service) Suspend(ctx context.Context, id, reason string) error {
	reason = strings.TrimSpace(reason)
	if len(reason) > 500 {
		return ErrInvalid
	}
	return s.mutateWorkspace(ctx, id, "workspace.suspended", map[string]string{"reason": reason}, func(q *dbsql.Queries) (int64, error) {
		n, err := q.SuspendWorkspace(ctx, dbsql.SuspendWorkspaceParams{ID: id, SuspendedReason: reason})
		if err == nil && n > 0 {
			err = q.RevokeWorkspaceSessions(ctx, id)
		}
		return n, err
	})
}

// SetPlan changes a workspace's plan: standard or premium (ADR 0028).
func (s *Service) SetPlan(ctx context.Context, id, plan string) error {
	if plan != "standard" && plan != "premium" {
		return ErrInvalid
	}
	return s.mutateWorkspace(ctx, id, "workspace.plan_changed", map[string]string{"plan": plan}, func(q *dbsql.Queries) (int64, error) {
		return q.SetWorkspacePlan(ctx, dbsql.SetWorkspacePlanParams{ID: id, Plan: plan})
	})
}

func (s *Service) Resume(ctx context.Context, id string) error {
	return s.mutateWorkspace(ctx, id, "workspace.resumed", nil, func(q *dbsql.Queries) (int64, error) {
		return q.ResumeWorkspace(ctx, id)
	})
}

func (s *Service) mutateWorkspace(ctx context.Context, id, action string, detail any, change func(*dbsql.Queries) (int64, error)) error {
	if !uuid(id).Valid {
		return ErrNotFound
	}
	data, err := json.Marshal(detail)
	if err != nil || detail == nil {
		data = []byte("{}")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		n, err := change(q)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return q.AuditOperatorWorkspace(ctx, dbsql.AuditOperatorWorkspaceParams{WorkspaceID: id, Action: action, Detail: data})
	})
}

// SetUserDisabled disables or enables an account across every workspace and ends its sessions.
func (s *Service) SetUserDisabled(ctx context.Context, id string, disabled bool) error {
	if !uuid(id).Valid {
		return ErrNotFound
	}
	action := "user.enabled"
	if disabled {
		action = "user.disabled"
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		n, err := q.SetUserDisabled(ctx, dbsql.SetUserDisabledParams{ID: id, Disabled: disabled})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if err := q.RevokeUserSessions(ctx, id); err != nil {
			return err
		}
		detail, _ := json.Marshal(map[string]string{"userId": id})
		return q.AuditOperatorUser(ctx, dbsql.AuditOperatorUserParams{UserID: id, Action: action, Detail: detail})
	})
}

// SetRole changes a member's role. A workspace keeps at least one enabled Administrator.
func (s *Service) SetRole(ctx context.Context, workspace, user, role string) error {
	if !slices.Contains(roles, role) {
		return ErrInvalid
	}
	if !uuid(workspace).Valid || !uuid(user).Valid {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		members, err := q.LockWorkspaceMembers(ctx, workspace)
		if err != nil {
			return err
		}
		found, administrators := false, 0
		for _, m := range members {
			if m.UserID == user {
				found = true
				continue
			}
			if m.Role == "Administrator" && !m.Disabled {
				administrators++
			}
		}
		if !found {
			return ErrNotFound
		}
		if role != "Administrator" && administrators == 0 {
			return ErrLastAdministrator
		}
		if _, err := q.SetMemberRole(ctx, dbsql.SetMemberRoleParams{WorkspaceID: workspace, UserID: user, Role: role}); err != nil {
			return err
		}
		// Sessions carry no role; the new role applies on the next request.
		detail, _ := json.Marshal(map[string]string{"userId": user, "role": role})
		return q.AuditOperatorWorkspace(ctx, dbsql.AuditOperatorWorkspaceParams{WorkspaceID: workspace, Action: "member.role_changed", Detail: detail})
	})
}

func (s *Service) Health(ctx context.Context) (system.Health, error) { return s.health.Health(ctx, "") }

func likeEscape(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

func uuid(id string) pgtype.UUID {
	var value pgtype.UUID
	if id != "" {
		_ = value.Scan(id)
	}
	return value
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func optional(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func encodeCursor(created time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(created.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func decodeCursor(cursor string) (time.Time, string, error) {
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", err
	}
	stamp, id, ok := strings.Cut(string(data), "|")
	if !ok {
		return time.Time{}, "", ErrInvalid
	}
	created, err := time.Parse(time.RFC3339Nano, stamp)
	return created, id, err
}
