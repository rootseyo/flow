package accounts

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	loginCodeLifetime = 10 * time.Minute
	loginCodeAttempts = 5
	// loginCodesPer15Minutes bounds the emails one account can trigger.
	loginCodesPer15Minutes = 10
)

var (
	// ErrLoginCode is a wrong code; the attempt continues.
	ErrLoginCode = errors.New("login_code_invalid")
	// ErrLoginCodeExpired ends the attempt: unknown, expired or too many tries.
	ErrLoginCodeExpired = errors.New("login_code_expired")
	// ErrLoginCodeLimit means too many codes were requested recently.
	ErrLoginCodeLimit = errors.New("login_code_limit")
)

// LoginCodeRequired reports whether password sign-ins need an emailed code:
// whenever the service can send email.
func (s *Service) LoginCodeRequired() bool { return s.mailer != nil }

func loginCodeHash(challenge, code string) []byte { return digest(challenge + ":" + code) }

// StartLoginCode emails a six-digit code for a sign-in whose password was
// verified, and returns the challenge the browser sends back with the code.
// workspace is empty for an account without a workspace.
func (s *Service) StartLoginCode(ctx context.Context, user, workspace, email string) (string, error) {
	if s.mailer == nil {
		return "", ErrMailUnavailable
	}
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("%06d", number.Int64())
	challenge := random()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		_ = q.CleanLoginCodes(ctx)
		recent, err := q.RecentLoginCodes(ctx, dbsql.RecentLoginCodesParams{UserID: user, CreatedAt: ts(time.Now().Add(-15 * time.Minute))})
		if err != nil {
			return err
		}
		if recent >= loginCodesPer15Minutes {
			return ErrLoginCodeLimit
		}
		var space pgtype.UUID
		_ = space.Scan(workspace)
		return q.CreateLoginCode(ctx, dbsql.CreateLoginCodeParams{
			ChallengeHash: digest(challenge), UserID: user, WorkspaceID: space,
			CodeHash: loginCodeHash(challenge, code), ExpiresAt: ts(time.Now().Add(loginCodeLifetime)),
		})
	})
	if err != nil {
		return "", err
	}
	body := "BrightFlow 로그인 인증번호: " + code + "\n\n10분 안에 로그인 화면에 입력하세요. 로그인하지 않았다면 비밀번호가 유출되었을 수 있으니 비밀번호를 바꾸세요.\n\n" +
		"Your BrightFlow sign-in code: " + code + "\n\nEnter it within 10 minutes. If you did not try to sign in, your password may be known to someone else: change it.\n"
	if err := s.deliver(ctx, email, "BrightFlow 로그인 인증번호 / Sign-in code "+code, body); err != nil {
		return "", err
	}
	return challenge, nil
}

// VerifyLoginCode checks the code and starts a session. Five wrong codes or
// ten minutes end the attempt.
func (s *Service) VerifyLoginCode(ctx context.Context, challenge, code string) (string, error) {
	if len(challenge) == 0 || len(challenge) > 128 {
		return "", ErrLoginCodeExpired
	}
	var session string
	var wrong bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		key := digest(challenge)
		row, err := q.LockLoginCode(ctx, key)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLoginCodeExpired
		}
		if err != nil {
			return err
		}
		if !row.Valid || row.Attempts >= loginCodeAttempts {
			_ = q.DeleteLoginCode(ctx, key)
			return nil
		}
		if len(code) != 6 || subtle.ConstantTimeCompare(loginCodeHash(challenge, code), row.CodeHash) != 1 {
			wrong = true
			if row.Attempts+1 >= loginCodeAttempts {
				return q.DeleteLoginCode(ctx, key)
			}
			return q.FailLoginCode(ctx, key)
		}
		if err := q.DeleteLoginCode(ctx, key); err != nil {
			return err
		}
		workspace := ""
		if row.WorkspaceID.Valid {
			workspace = row.WorkspaceID.String()
		} else if workspace, err = s.ensureWorkspace(ctx, q, row.UserID, "signup"); err != nil {
			return err
		}
		session, err = s.store.StartSession(ctx, q, row.UserID, workspace)
		return err
	})
	switch {
	case err != nil:
		return "", err
	case wrong:
		return "", ErrLoginCode
	case session == "":
		return "", ErrLoginCodeExpired
	}
	return session, nil
}
