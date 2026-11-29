package accounts

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Linking Google to an account and changing the email address (ADR 0020).

var (
	ErrGoogleEmailMismatch = errors.New("google_email_mismatch")
	ErrGoogleInUse         = errors.New("google_in_use")
	ErrGoogleLinked        = errors.New("google_already_linked")
	ErrPasswordRequired    = errors.New("password_required")
	ErrSameEmail           = errors.New("same_email")
)

const emailChangeLifetime = 24 * time.Hour

// BeginGoogleLink starts a Google authorization that links the returning
// subject to user. Like sign-in, the browser binding nonce must come back.
func (s *Service) BeginGoogleLink(ctx context.Context, user string) (string, string, error) {
	if s.cfg.Google == nil {
		return "", "", ErrFailed
	}
	q := dbsql.New(s.pool)
	if _, err := q.GoogleIdentityOf(ctx, user); err == nil {
		return "", "", ErrGoogleLinked
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", "", err
	}
	return s.beginGoogle(ctx, false, auth.UUID(user))
}

func (s *Service) beginGoogle(ctx context.Context, accepted bool, link pgtype.UUID) (string, string, error) {
	g := s.cfg.Google
	state, verifier, nonce, binding := random(), random(), random(), random()
	q := dbsql.New(s.pool)
	_ = q.CleanPendingLogins(ctx)
	if err := q.CreatePendingLogin(ctx, dbsql.CreatePendingLoginParams{
		StateHash: digest(state), BindingHash: digest(binding), Verifier: verifier, Nonce: nonce,
		Accepted: accepted, ExpiresAt: ts(time.Now().Add(pendingLifetime)), LinkUserID: link,
	}); err != nil {
		return "", "", err
	}
	challenge := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"client_id": {g.ClientID}, "redirect_uri": {s.GoogleCallback()}, "response_type": {"code"},
		"scope": {"openid email profile"}, "state": {state}, "nonce": {nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"},
		"prompt": {"select_account"},
	}
	return g.AuthURL + "?" + query.Encode(), binding, nil
}

// linkGoogle attaches a verified Google subject to user. The Google address
// must be the account's address, so linking never moves an identity between
// people, and a subject already used by another account is refused.
func (s *Service) linkGoogle(ctx context.Context, user string, c claims) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		row, err := q.GetAccount(ctx, user)
		if err != nil {
			return err
		}
		if NormalizeEmail(c.Email) != row.Email {
			return ErrGoogleEmailMismatch
		}
		if row.Google {
			return ErrGoogleLinked
		}
		if _, err := q.FindIdentity(ctx, dbsql.FindIdentityParams{Provider: GoogleProvider, Subject: c.Subject}); err == nil {
			return ErrGoogleInUse
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		n, err := q.InsertIdentity(ctx, dbsql.InsertIdentityParams{Provider: GoogleProvider, Subject: c.Subject, UserID: user})
		if err == nil && n == 0 {
			err = ErrGoogleInUse
		}
		return err
	})
}

// UnlinkGoogle removes the Google identity. The account must keep a way to
// sign in, so it needs a password, which also confirms the request.
func (s *Service) UnlinkGoogle(ctx context.Context, user, password string) error {
	q := dbsql.New(s.pool)
	row, err := q.GetAccount(ctx, user)
	if err != nil {
		return err
	}
	if row.PasswordHash == "" {
		return ErrPasswordRequired
	}
	if !auth.Verify(password, row.PasswordHash) {
		return ErrWrongPassword
	}
	_, err = q.DeleteGoogleIdentity(ctx, user)
	return err
}

// RequestEmailChange emails a confirmation link to the new address. The
// password confirms the request; Google-only accounts set a password first.
// An address that belongs to another account gets no mail, and the response
// is the same, so the request does not reveal which addresses have accounts.
func (s *Service) RequestEmailChange(ctx context.Context, user, password, email string) error {
	if s.mailer == nil {
		return ErrMailUnavailable
	}
	email = NormalizeEmail(email)
	if email == "" {
		return ErrInvalidSignup
	}
	q := dbsql.New(s.pool)
	row, err := q.GetAccount(ctx, user)
	if err != nil {
		return err
	}
	if row.PasswordHash == "" {
		return ErrPasswordRequired
	}
	if !auth.Verify(password, row.PasswordHash) {
		return ErrWrongPassword
	}
	if email == row.Email {
		return ErrSameEmail
	}
	if used, err := q.EmailInUse(ctx, email); err != nil || used {
		return err
	}
	token, ok, err := s.issueChange(ctx, user, email)
	if err != nil || !ok {
		return err
	}
	link := s.cfg.PublicURL + "/api/auth/email?token=" + token
	body := "BrightFlow 계정의 이메일 주소를 이 주소로 바꾸려면 아래 링크를 여세요. 링크는 24시간 동안 한 번만 쓸 수 있습니다.\n\n" +
		link + "\n\nTo change your BrightFlow email address to this one, open the link above within 24 hours.\n\n" +
		"요청하지 않았다면 이 메일을 무시하세요. / If you did not ask for this, ignore this email.\n"
	return s.deliver(ctx, email, "BrightFlow 이메일 주소 변경 / Confirm your new email", body)
}

// issueChange stores an email change link; a new one replaces earlier ones.
func (s *Service) issueChange(ctx context.Context, user, email string) (string, bool, error) {
	token := random()
	ok := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		recent, err := q.RecentEmailTokens(ctx, dbsql.RecentEmailTokensParams{UserID: user, Purpose: "email_change", CreatedAt: ts(time.Now().Add(-time.Hour))})
		if err != nil || recent >= emailsPerHour {
			return err
		}
		if err := q.InvalidateEmailTokens(ctx, dbsql.InvalidateEmailTokensParams{UserID: user, Purpose: "email_change"}); err != nil {
			return err
		}
		ok = true
		return q.CreateEmailToken(ctx, dbsql.CreateEmailTokenParams{
			TokenHash: digest(token), UserID: user, Purpose: "email_change", ExpiresAt: ts(time.Now().Add(emailChangeLifetime)),
			NewEmail: pgtype.Text{String: email, Valid: true},
		})
	})
	return token, ok, err
}

// ConfirmEmailChange consumes the link and moves the account to the new
// address. Sessions stay; the previous address is told about the change.
func (s *Service) ConfirmEmailChange(ctx context.Context, token string) error {
	var previous, next string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		link, err := q.ConsumeEmailToken(ctx, dbsql.ConsumeEmailTokenParams{TokenHash: digest(token), Purpose: "email_change"})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !link.NewEmail.Valid) {
			return ErrLinkInvalid
		}
		if err != nil {
			return err
		}
		row, err := q.GetAccount(ctx, link.UserID)
		if err != nil {
			return err
		}
		previous, next = row.Email, link.NewEmail.String
		n, err := q.ChangeAccountEmail(ctx, dbsql.ChangeAccountEmailParams{ID: link.UserID, Email: next})
		if isUniqueViolation(err) {
			return ErrEmailInUse
		}
		if err == nil && n == 0 {
			return ErrLinkInvalid
		}
		if err != nil {
			return err
		}
		// Reset links sent to the previous address must not work any more.
		return q.InvalidateEmailTokens(ctx, dbsql.InvalidateEmailTokensParams{UserID: link.UserID, Purpose: "reset"})
	})
	if err != nil {
		return err
	}
	body := fmt.Sprintf("BrightFlow 계정의 이메일 주소가 %s(으)로 바뀌었습니다. 직접 바꾸지 않았다면 고객 지원에 바로 알려 주세요.\n\n"+
		"The email address of your BrightFlow account was changed to %s. If you did not do this, contact support now.\n", next, next)
	_ = s.deliver(ctx, previous, "BrightFlow 이메일 주소 변경됨 / Your email address was changed", body)
	return nil
}
