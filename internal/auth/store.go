package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrDenied = errors.New("invalid credentials")

// ErrSuspended and ErrDisabled are returned only after the password was verified,
// so they reveal nothing to someone who does not know it.
var (
	ErrSuspended  = errors.New("workspace suspended")
	ErrDisabled   = errors.New("account disabled")
	ErrUnverified = errors.New("email not verified")
)

// NoWorkspace is returned after a correct password for an account that
// belongs to no workspace; the accounts service gives it a new one.
type NoWorkspace struct{ UserID string }

func (NoWorkspace) Error() string { return "account has no workspace" }

type Identity struct {
	UserID      string `json:"-"`
	Email       string `json:"email"`
	Workspace   string `json:"workspace"`
	WorkspaceID string `json:"workspaceId"`
	Role        string `json:"role"`
	Timezone    string `json:"timezone"`
	// Policy versions the account last accepted; compared with the published
	// versions to ask for consent again after the terms change.
	TermsVersion   string `json:"-"`
	PrivacyVersion string `json:"-"`
}
type Store struct {
	DB        *pgxpool.Pool
	dummyHash string
}

func NewStore(db *pgxpool.Pool) *Store { return &Store{DB: db, dummyHash: Hash(rand.Text())} }

// CreateAccount creates a verified password account that administers a new
// workspace. Operators use it (the create-account command and tests); customers
// sign up through the accounts service.
func (s *Store) CreateAccount(ctx context.Context, email, password, workspace, timezone string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		queries := dbsql.New(tx)
		userID, err := queries.CreateUser(ctx, dbsql.CreateUserParams{Email: strings.ToLower(email), PasswordHash: pgtype.Text{String: Hash(password), Valid: true}})
		if err != nil {
			return err
		}
		workspaceID, err := queries.CreateWorkspace(ctx, dbsql.CreateWorkspaceParams{Name: workspace, Timezone: timezone})
		if err != nil {
			return err
		}
		if err = queries.AddAdministrator(ctx, dbsql.AddAdministratorParams{WorkspaceID: workspaceID, UserID: userID}); err != nil {
			return err
		}
		return queries.AuditAccountCreated(ctx, dbsql.AuditAccountCreatedParams{WorkspaceID: workspaceID, ActorID: UUID(userID)})
	})
}

const SessionLifetime = 12 * time.Hour

func tokenDigest(token string) []byte { sum := sha256.Sum256([]byte(token)); return sum[:] }
func (s *Store) Login(ctx context.Context, email, password string) (string, error) {
	user, workspace, err := s.Authenticate(ctx, email, password)
	if err != nil {
		return "", err
	}
	return s.StartSession(ctx, dbsql.New(s.DB), user, workspace)
}

// Authenticate checks a password sign-in without starting a session and
// returns the account and its workspace.
func (s *Store) Authenticate(ctx context.Context, email, password string) (string, string, error) {
	queries := dbsql.New(s.DB)
	account, err := queries.FindLogin(ctx, strings.ToLower(email))
	if errors.Is(err, pgx.ErrNoRows) {
		Verify(password, s.dummyHash)
		return "", "", ErrDenied
	}
	if err != nil {
		return "", "", err
	}
	if !Verify(password, account.PasswordHash) {
		return "", "", ErrDenied
	}
	switch {
	case account.Disabled:
		return "", "", ErrDisabled
	case !account.Verified:
		return "", "", ErrUnverified
	case account.WorkspaceID == "":
		// A verified account that left or was removed from its last workspace.
		return "", "", NoWorkspace{UserID: account.ID}
	case account.Suspended:
		return "", "", ErrSuspended
	}
	return account.ID, account.WorkspaceID, nil
}

// StartSession issues a session token for a member of workspace.
func (s *Store) StartSession(ctx context.Context, queries *dbsql.Queries, user, workspace string) (string, error) {
	secret := make([]byte, 32)
	rand.Read(secret)
	token := base64.RawURLEncoding.EncodeToString(secret)
	if err := queries.CreateSession(ctx, dbsql.CreateSessionParams{UserID: user, WorkspaceID: workspace, TokenHash: tokenDigest(token), LifetimeSeconds: SessionLifetime.Seconds()}); err != nil {
		return "", err
	}
	return token, queries.TouchLogin(ctx, user)
}

// UUID converts a known-valid UUID string for nullable columns.
func UUID(id string) pgtype.UUID {
	var value pgtype.UUID
	_ = value.Scan(id)
	return value
}

func (s *Store) Me(ctx context.Context, token string) (Identity, error) {
	row, err := dbsql.New(s.DB).SessionIdentity(ctx, tokenDigest(token))
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrDenied
	}
	return Identity{UserID: row.UserID, Email: row.Email, Workspace: row.Workspace, WorkspaceID: row.WorkspaceID, Role: row.Role, Timezone: row.Timezone, TermsVersion: row.TermsVersion, PrivacyVersion: row.PrivacyVersion}, err
}

// EndSession revokes a session inside the caller's transaction.
func (s *Store) EndSession(ctx context.Context, queries *dbsql.Queries, token string) error {
	return queries.RevokeSession(ctx, tokenDigest(token))
}

func (s *Store) Logout(ctx context.Context, token string) error {
	return dbsql.New(s.DB).RevokeSession(ctx, tokenDigest(token))
}
