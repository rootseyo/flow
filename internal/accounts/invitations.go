package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
)

// Members and invitations. An Administrator invites an address with a role;
// the link is shown once (to copy) and emailed when mail is configured. Only
// an account whose verified address matches can accept, so a forwarded link
// is useless to anyone else.

var (
	ErrInvalidInvitation = errors.New("invalid_invitation")
	ErrAlreadyMember     = errors.New("already_member")
	ErrInvitationLimit   = errors.New("invitation_limit_reached")
	ErrInvitationEmail   = errors.New("invitation_email_mismatch")
	ErrLastAdministrator = errors.New("last_administrator")
	ErrMemberNotFound    = errors.New("member_not_found")
	ErrNotMember         = errors.New("not_a_member")
)

var Roles = []string{"Administrator", "Operator", "Editor", "Viewer"}

const (
	invitationLifetime   = 7 * 24 * time.Hour
	maxOpenInvitations   = 50
	invitationsPerHour   = 20
	maxWorkspaceAccounts = 100
)

type Member struct {
	ID       string `json:"id"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	Disabled bool   `json:"disabled"`
}

type Invitation struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	InvitedBy string    `json:"invitedBy,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	// Link is returned only when the invitation is created.
	Link string `json:"link,omitempty"`
	// Emailed reports whether the link was also sent by email.
	Emailed bool `json:"emailed"`
}

// InvitationInfo is what the holder of a link may see before accepting.
type InvitationInfo struct {
	Workspace string    `json:"workspace"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	InvitedBy string    `json:"invitedBy,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type Workspace struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Suspended bool   `json:"suspended"`
}

func auditMember(ctx context.Context, q *dbsql.Queries, workspace, actor, action string, detail map[string]string) error {
	data, _ := json.Marshal(detail)
	return q.AuditMember(ctx, dbsql.AuditMemberParams{WorkspaceID: workspace, ActorID: auth.UUID(actor), Action: action, Detail: data})
}

func (s *Service) Members(ctx context.Context, workspace string) ([]Member, error) {
	rows, err := dbsql.New(s.pool).ListMembers(ctx, workspace)
	members := make([]Member, 0, len(rows))
	for _, r := range rows {
		members = append(members, Member{ID: r.ID, Email: r.Email, Name: r.Name, Role: r.Role, Disabled: r.Disabled})
	}
	return members, err
}

func (s *Service) Invitations(ctx context.Context, workspace string) ([]Invitation, error) {
	rows, err := dbsql.New(s.pool).ListInvitations(ctx, workspace)
	items := make([]Invitation, 0, len(rows))
	for _, r := range rows {
		items = append(items, Invitation{ID: r.ID, Email: r.Email, Role: r.Role, InvitedBy: r.InvitedBy, CreatedAt: r.CreatedAt.Time, ExpiresAt: r.ExpiresAt.Time})
	}
	return items, err
}

// Invite creates an invitation, replacing an open one for the same address.
func (s *Service) Invite(ctx context.Context, actor auth.Identity, email, role string) (Invitation, error) {
	email = NormalizeEmail(email)
	if email == "" || !slices.Contains(Roles, role) {
		return Invitation{}, ErrInvalidInvitation
	}
	token := random()
	var row dbsql.CreateInvitationRow
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if _, err := q.LockWorkspaceMembers(ctx, actor.WorkspaceID); err != nil {
			return err
		}
		if member, err := q.IsMemberByEmail(ctx, dbsql.IsMemberByEmailParams{WorkspaceID: actor.WorkspaceID, Email: email}); err != nil || member {
			if err == nil {
				err = ErrAlreadyMember
			}
			return err
		}
		if err := q.RevokeOpenInvitationFor(ctx, dbsql.RevokeOpenInvitationForParams{WorkspaceID: actor.WorkspaceID, Email: email}); err != nil {
			return err
		}
		open, err := q.CountOpenInvitations(ctx, actor.WorkspaceID)
		if err != nil {
			return err
		}
		recent, err := q.RecentInvitations(ctx, actor.WorkspaceID)
		if err != nil {
			return err
		}
		if open >= maxOpenInvitations || recent >= invitationsPerHour {
			return ErrInvitationLimit
		}
		row, err = q.CreateInvitation(ctx, dbsql.CreateInvitationParams{
			WorkspaceID: actor.WorkspaceID, Email: email, Role: role, TokenHash: digest(token),
			InvitedBy: auth.UUID(actor.UserID), ExpiresAt: ts(time.Now().Add(invitationLifetime)),
		})
		if err != nil {
			return err
		}
		return auditMember(ctx, q, actor.WorkspaceID, actor.UserID, "member.invited", map[string]string{"email": email, "role": role})
	})
	if err != nil {
		return Invitation{}, err
	}
	invitation := Invitation{ID: row.ID, Email: row.Email, Role: row.Role, CreatedAt: row.CreatedAt.Time, ExpiresAt: row.ExpiresAt.Time,
		Link: s.cfg.PublicURL + "/?invite=" + token}
	if s.mailer != nil {
		body := actor.Email + " 님이 BrightFlow 워크스페이스 \"" + actor.Workspace + "\"에 초대했습니다. 아래 링크는 7일 동안 유효하며, " + email + " 계정으로만 수락할 수 있습니다.\n\n" +
			invitation.Link + "\n\n" + actor.Email + " invited you to the BrightFlow workspace \"" + actor.Workspace + "\". The link works for 7 days and only for " + email + ".\n"
		invitation.Emailed = s.mailer.Send(ctx, email, "BrightFlow 워크스페이스 초대 / Workspace invitation", body) == nil
	}
	return invitation, nil
}

func (s *Service) RevokeInvitation(ctx context.Context, actor auth.Identity, id string) error {
	if !auth.UUID(id).Valid {
		return pgx.ErrNoRows
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		n, err := q.RevokeInvitation(ctx, dbsql.RevokeInvitationParams{ID: id, WorkspaceID: actor.WorkspaceID})
		if err != nil {
			return err
		}
		if n == 0 {
			return pgx.ErrNoRows
		}
		return auditMember(ctx, q, actor.WorkspaceID, actor.UserID, "member.invitation_revoked", map[string]string{"invitation": id})
	})
}

// LookupInvitation describes an open invitation to the holder of its link.
func (s *Service) LookupInvitation(ctx context.Context, token string) (InvitationInfo, error) {
	row, err := dbsql.New(s.pool).FindInvitation(ctx, digest(token))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Suspended) {
		return InvitationInfo{}, ErrLinkInvalid
	}
	return InvitationInfo{Workspace: row.Workspace, Email: row.Email, Role: row.Role, InvitedBy: row.InvitedBy, ExpiresAt: row.ExpiresAt.Time}, err
}

// AcceptInvitation adds the signed-in account to the invited workspace and
// returns a session for it. The account's address must match the invitation.
func (s *Service) AcceptInvitation(ctx context.Context, actor auth.Identity, token string) (string, error) {
	var session string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		invitation, err := q.LockInvitation(ctx, digest(token))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLinkInvalid
		}
		if err != nil {
			return err
		}
		if NormalizeEmail(actor.Email) != invitation.Email {
			return ErrInvitationEmail
		}
		if err := join(ctx, q, actor.UserID, invitation.ID, invitation.WorkspaceID, invitation.Role); err != nil {
			return err
		}
		session, err = s.store.StartSession(ctx, q, actor.UserID, invitation.WorkspaceID)
		return err
	})
	return session, err
}

// join adds a member (an existing member keeps their role) and marks the invitation used.
func join(ctx context.Context, q *dbsql.Queries, user, invitation, workspace, role string) error {
	members, err := q.LockWorkspaceMembers(ctx, workspace)
	if err != nil {
		return err
	}
	if len(members) >= maxWorkspaceAccounts {
		return ErrInvitationLimit
	}
	if _, err := q.AddMember(ctx, dbsql.AddMemberParams{WorkspaceID: workspace, UserID: user, Role: role}); err != nil {
		return err
	}
	if err := q.MarkInvitationAccepted(ctx, dbsql.MarkInvitationAcceptedParams{ID: invitation, AcceptedBy: auth.UUID(user)}); err != nil {
		return err
	}
	return auditMember(ctx, q, workspace, user, "member.joined", map[string]string{"role": role})
}

// joinInvited accepts the newest open invitation for a new account's address.
func joinInvited(ctx context.Context, q *dbsql.Queries, user, email string) (string, bool, error) {
	invitation, err := q.NewestInvitationFor(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if err := join(ctx, q, user, invitation.ID, invitation.WorkspaceID, invitation.Role); err != nil {
		return "", false, err
	}
	return invitation.WorkspaceID, true, nil
}

// SetMemberRole changes a member's role; a workspace keeps at least one
// enabled Administrator.
func (s *Service) SetMemberRole(ctx context.Context, actor auth.Identity, user, role string) error {
	if !slices.Contains(Roles, role) {
		return ErrInvalidInvitation
	}
	return s.changeMember(ctx, actor, user, func(q *dbsql.Queries, others int) error {
		if role != "Administrator" && others == 0 {
			return ErrLastAdministrator
		}
		if _, err := q.SetMemberRole(ctx, dbsql.SetMemberRoleParams{WorkspaceID: actor.WorkspaceID, UserID: user, Role: role}); err != nil {
			return err
		}
		return auditMember(ctx, q, actor.WorkspaceID, actor.UserID, "member.role_changed", map[string]string{"userId": user, "role": role})
	})
}

// RemoveMember removes a member (or the caller, to leave). Their sessions for
// this workspace end with the membership.
func (s *Service) RemoveMember(ctx context.Context, actor auth.Identity, user string) error {
	return s.changeMember(ctx, actor, user, func(q *dbsql.Queries, others int) error {
		if others == 0 {
			return ErrLastAdministrator
		}
		if _, err := q.RemoveMember(ctx, dbsql.RemoveMemberParams{WorkspaceID: actor.WorkspaceID, UserID: user}); err != nil {
			return err
		}
		action := "member.removed"
		if user == actor.UserID {
			action = "member.left"
		}
		return auditMember(ctx, q, actor.WorkspaceID, actor.UserID, action, map[string]string{"userId": user})
	})
}

// changeMember locks the members and passes the number of other enabled
// Administrators when the target is (or would stop being) one; otherwise a large number.
func (s *Service) changeMember(ctx context.Context, actor auth.Identity, user string, change func(*dbsql.Queries, int) error) error {
	if !auth.UUID(user).Valid {
		return ErrMemberNotFound
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		members, err := q.LockWorkspaceMembers(ctx, actor.WorkspaceID)
		if err != nil {
			return err
		}
		found, target, others := false, "", 0
		for _, m := range members {
			if m.UserID == user {
				found, target = true, m.Role
				continue
			}
			if m.Role == "Administrator" && !m.Disabled {
				others++
			}
		}
		if !found {
			return ErrMemberNotFound
		}
		if target != "Administrator" {
			others = len(members) + 1 // the target is not an Administrator: no guard needed
		}
		return change(q, others)
	})
}

// StartWithoutWorkspace signs in a verified account that belongs to no
// workspace: it joins an open invitation or gets a new workspace of its own.
func (s *Service) StartWithoutWorkspace(ctx context.Context, user string) (string, error) {
	var session string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		workspace, err := s.ensureWorkspace(ctx, q, user, "signup")
		if err != nil {
			return err
		}
		session, err = s.store.StartSession(ctx, q, user, workspace)
		return err
	})
	return session, err
}

// Workspaces lists the workspaces the account belongs to.
func (s *Service) Workspaces(ctx context.Context, user string) ([]Workspace, error) {
	rows, err := dbsql.New(s.pool).UserWorkspaces(ctx, user)
	items := make([]Workspace, 0, len(rows))
	for _, r := range rows {
		items = append(items, Workspace{ID: r.ID, Name: r.Name, Role: r.Role, Suspended: r.Suspended})
	}
	return items, err
}

// SwitchWorkspace ends the current session and starts one in another
// workspace the account belongs to.
func (s *Service) SwitchWorkspace(ctx context.Context, actor auth.Identity, current, workspace string) (string, error) {
	var session string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		rows, err := q.UserWorkspaces(ctx, actor.UserID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rows, func(r dbsql.UserWorkspacesRow) bool { return r.ID == workspace })
		if i < 0 {
			return ErrNotMember
		}
		if rows[i].Suspended {
			return ErrSuspended
		}
		if err := s.store.EndSession(ctx, q, current); err != nil {
			return err
		}
		session, err = s.store.StartSession(ctx, q, actor.UserID, workspace)
		return err
	})
	return session, err
}
