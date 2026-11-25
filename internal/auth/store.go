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
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrConfigured = errors.New("setup is already complete")
var ErrDenied = errors.New("invalid credentials")

type Identity struct {
	UserID      string `json:"-"`
	Email       string `json:"email"`
	Workspace   string `json:"workspace"`
	WorkspaceID string `json:"workspaceId"`
	Role        string `json:"role"`
	Timezone    string `json:"timezone"`
}
type Store struct {
	DB        *pgxpool.Pool
	dummyHash string
}

func NewStore(db *pgxpool.Pool) *Store { return &Store{DB: db, dummyHash: Hash(rand.Text())} }
func (s *Store) Configured(ctx context.Context) (bool, error) {
	return dbsql.New(s.DB).Configured(ctx)
}
func (s *Store) Setup(ctx context.Context, email, password, workspace, timezone string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		queries := dbsql.New(tx)
		claimed, err := queries.ClaimSetup(ctx)
		if err != nil {
			return err
		}
		if claimed == 0 {
			return ErrConfigured
		}
		userID, err := queries.CreateUser(ctx, dbsql.CreateUserParams{Email: strings.ToLower(email), PasswordHash: Hash(password)})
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
		return queries.AuditSetup(ctx, dbsql.AuditSetupParams{WorkspaceID: workspaceID, ActorID: userID})
	})
}

const SessionLifetime = 12 * time.Hour

func tokenDigest(token string) []byte { sum := sha256.Sum256([]byte(token)); return sum[:] }
func (s *Store) Login(ctx context.Context, email, password string) (string, error) {
	queries := dbsql.New(s.DB)
	account, err := queries.FindLogin(ctx, strings.ToLower(email))
	if errors.Is(err, pgx.ErrNoRows) {
		Verify(password, s.dummyHash)
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	if !Verify(password, account.PasswordHash) {
		return "", ErrDenied
	}
	secret := make([]byte, 32)
	rand.Read(secret)
	token := base64.RawURLEncoding.EncodeToString(secret)
	err = queries.CreateSession(ctx, dbsql.CreateSessionParams{UserID: account.ID, WorkspaceID: account.WorkspaceID, TokenHash: tokenDigest(token), LifetimeSeconds: SessionLifetime.Seconds()})
	return token, err
}

func (s *Store) Me(ctx context.Context, token string) (Identity, error) {
	row, err := dbsql.New(s.DB).SessionIdentity(ctx, tokenDigest(token))
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrDenied
	}
	return Identity{UserID: row.UserID, Email: row.Email, Workspace: row.Workspace, WorkspaceID: row.WorkspaceID, Role: row.Role, Timezone: row.Timezone}, err
}
func (s *Store) Logout(ctx context.Context, token string) error {
	return dbsql.New(s.DB).RevokeSession(ctx, tokenDigest(token))
}
