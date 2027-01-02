package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Error codes. Those returned by HTTP handlers are also locale keys in the UI.
var (
	ErrInvalidSignup   = errors.New("invalid_signup")
	ErrPassword        = errors.New("invalid_password")
	ErrPolicies        = errors.New("terms_required")
	ErrSignupClosed    = errors.New("signup_closed")
	ErrMailUnavailable = errors.New("mail_unavailable")
	ErrLinkInvalid     = errors.New("link_invalid")
	ErrWrongPassword   = errors.New("wrong_password")
	ErrConfirm         = errors.New("confirmation_mismatch")
	ErrSharedWorkspace = errors.New("shared_workspace")
	ErrDisabled        = errors.New("account_disabled")
	ErrSuspended       = errors.New("workspace_suspended")
	ErrEmailInUse      = errors.New("email_in_use")
	ErrDenied          = errors.New("access_denied")
	ErrFailed          = errors.New("auth_failed")
)

const (
	verifyLifetime = 24 * time.Hour
	resetLifetime  = time.Hour
	// At most this many emails of one kind per account per hour.
	emailsPerHour = 3
	MinPassword   = 12
)

type Service struct {
	cfg    *Config
	pool   *pgxpool.Pool
	store  *auth.Store
	mailer Mailer
	client *http.Client
}

// New creates the service. mailer may be nil (email sign-up and reset are then
// unavailable); client is used for Google and defaults to a 10-second client.
func New(cfg *Config, pool *pgxpool.Pool, store *auth.Store, mailer Mailer, client *http.Client) *Service {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	copy := *client
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Service{cfg: cfg, pool: pool, store: store, mailer: mailer, client: &copy}
}

// Status is what the sign-in page needs to know.
type Status struct {
	Signup         bool   `json:"signup"`
	Email          bool   `json:"email"`
	Google         bool   `json:"google"`
	PasswordReset  bool   `json:"passwordReset"`
	TermsURL       string `json:"termsUrl,omitempty"`
	PrivacyURL     string `json:"privacyUrl,omitempty"`
	TermsVersion   string `json:"termsVersion,omitempty"`
	PrivacyVersion string `json:"privacyVersion,omitempty"`
}

func (s *Service) Status() Status {
	open := s.cfg.SignupOpen()
	return Status{
		Signup: open, Email: open && s.mailer != nil, Google: s.cfg.Google != nil, PasswordReset: s.mailer != nil,
		TermsURL: s.cfg.TermsURL, PrivacyURL: s.cfg.PrivacyURL, TermsVersion: s.cfg.TermsVersion, PrivacyVersion: s.cfg.PrivacyVersion,
	}
}

func random() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func digest(value string) []byte { sum := sha256.Sum256([]byte(value)); return sum[:] }

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// NormalizeEmail returns the lower-cased address or "" when it is not a plain address.
func NormalizeEmail(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	addr, err := parseAddress(value)
	if err != nil || addr.Address != value || len(value) > 254 {
		return ""
	}
	return value
}

func cleanName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if utf8.RuneCountInString(name) > 80 {
		name = string([]rune(name)[:80])
	}
	return name
}

func validPassword(p string) bool { return utf8.RuneCountInString(p) >= MinPassword && len(p) <= 256 }

type SignupInput struct {
	Email, Password, Name        string
	TermsVersion, PrivacyVersion string
}

// Signup creates an unverified account and emails a verification link. The
// response does not reveal whether the address already has an account: an
// unverified account gets a fresh link, a verified one gets nothing.
func (s *Service) Signup(ctx context.Context, in SignupInput) error {
	if !s.cfg.SignupOpen() || s.mailer == nil {
		return ErrSignupClosed
	}
	email, name := NormalizeEmail(in.Email), cleanName(in.Name)
	if email == "" || name == "" {
		return ErrInvalidSignup
	}
	if !validPassword(in.Password) {
		return ErrPassword
	}
	if in.TermsVersion != s.cfg.TermsVersion || in.PrivacyVersion != s.cfg.PrivacyVersion {
		return ErrPolicies
	}
	q := dbsql.New(s.pool)
	hash := auth.Hash(in.Password)
	existing, err := q.FindAccountByEmail(ctx, email)
	if err == nil {
		if !existing.Verified && existing.HasPassword && !existing.Disabled {
			// Someone else may have signed up with this address first. The new
			// link carries this sign-up's password: whoever opens it gets the
			// password they chose, never the earlier one. The latest password
			// is also stored for links sent by "resend".
			if err := q.SetPassword(ctx, dbsql.SetPasswordParams{ID: existing.ID, PasswordHash: pgtype.Text{String: hash, Valid: true}}); err != nil {
				return err
			}
			return s.sendVerification(ctx, existing.ID, email, hash)
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	id, err := q.CreateAccount(ctx, dbsql.CreateAccountParams{
		Email: email, Name: name, PasswordHash: pgtype.Text{String: hash, Valid: true},
		TermsVersion: s.cfg.TermsVersion, PrivacyVersion: s.cfg.PrivacyVersion,
	})
	if isUniqueViolation(err) {
		return nil // a concurrent sign-up with the same address
	}
	if err != nil {
		return err
	}
	return s.sendVerification(ctx, id, email, hash)
}

// ResendVerification sends a new link to an unverified account. Unknown
// addresses are ignored so the response reveals nothing.
func (s *Service) ResendVerification(ctx context.Context, email string) error {
	if s.mailer == nil {
		return ErrMailUnavailable
	}
	email = NormalizeEmail(email)
	account, err := dbsql.New(s.pool).FindAccountByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (account.Verified || account.Disabled)) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.sendVerification(ctx, account.ID, email, "")
}

// sendVerification emails a verification link. password is the hash the link
// applies when opened; empty keeps the stored password.
func (s *Service) sendVerification(ctx context.Context, user, email, password string) error {
	token, ok, err := s.issue(ctx, user, "verify", verifyLifetime, password)
	if err != nil || !ok {
		return err
	}
	link := s.cfg.PublicURL + "/api/auth/verify?token=" + token
	body := "BrightFlow 가입을 완료하려면 아래 링크를 열어 이메일 주소를 확인하세요. 링크는 24시간 동안 한 번만 쓸 수 있습니다.\n\n" +
		link + "\n\nTo finish signing up for BrightFlow, open the link above within 24 hours.\n\n" +
		"가입하지 않았다면 이 메일을 무시하세요. / If you did not sign up, ignore this email.\n"
	return s.deliver(ctx, email, "BrightFlow 이메일 주소 확인 / Confirm your email", body)
}

// issue stores a new link and returns ok=false (and sends nothing) when the
// hourly limit is reached. A new reset link invalidates earlier ones. Earlier
// verification links stay valid until one is used, so that a sign-up by
// someone else cannot invalidate the owner's own link.
func (s *Service) issue(ctx context.Context, user, purpose string, lifetime time.Duration, password string) (string, bool, error) {
	token := random()
	ok := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		_ = q.CleanEmailTokens(ctx)
		recent, err := q.RecentEmailTokens(ctx, dbsql.RecentEmailTokensParams{UserID: user, Purpose: purpose, CreatedAt: ts(time.Now().Add(-time.Hour))})
		if err != nil || recent >= emailsPerHour {
			return err
		}
		if purpose == "reset" {
			if err := q.InvalidateEmailTokens(ctx, dbsql.InvalidateEmailTokensParams{UserID: user, Purpose: purpose}); err != nil {
				return err
			}
		}
		ok = true
		return q.CreateEmailToken(ctx, dbsql.CreateEmailTokenParams{
			TokenHash: digest(token), UserID: user, Purpose: purpose, ExpiresAt: ts(time.Now().Add(lifetime)),
			PasswordHash: pgtype.Text{String: password, Valid: password != ""},
		})
	})
	return token, ok, err
}

func (s *Service) deliver(ctx context.Context, to, subject, body string) error {
	if err := s.mailer.Send(ctx, to, subject, body); err != nil {
		slog.Error("Account email failed", "error", err)
		return ErrMailUnavailable
	}
	return nil
}

// Verify consumes a verification link, creates the account's workspace if it
// has none, and starts a session.
func (s *Service) Verify(ctx context.Context, token string) (string, error) {
	var session string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		link, err := q.ConsumeEmailToken(ctx, dbsql.ConsumeEmailTokenParams{TokenHash: digest(token), Purpose: "verify"})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLinkInvalid
		}
		if err != nil {
			return err
		}
		user := link.UserID
		if link.PasswordHash.Valid {
			if err := q.SetPassword(ctx, dbsql.SetPasswordParams{ID: user, PasswordHash: link.PasswordHash}); err != nil {
				return err
			}
		}
		// The other outstanding links (other sign-ups for this address) expire now.
		if err := q.InvalidateEmailTokens(ctx, dbsql.InvalidateEmailTokensParams{UserID: user, Purpose: "verify"}); err != nil {
			return err
		}
		if err := q.MarkEmailVerified(ctx, user); err != nil {
			return err
		}
		workspace, err := s.ensureWorkspace(ctx, q, user, "signup")
		if err != nil {
			return err
		}
		session, err = s.store.StartSession(ctx, q, user, workspace)
		return err
	})
	return session, err
}

// ensureWorkspace returns the account's workspace, creating one on first use.
func (s *Service) ensureWorkspace(ctx context.Context, q *dbsql.Queries, user, via string) (string, error) {
	member, err := q.FindMembership(ctx, user)
	if err == nil {
		if member.Suspended {
			return "", ErrSuspended
		}
		return member.WorkspaceID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	account, err := q.GetAccount(ctx, user)
	if err != nil {
		return "", err
	}
	// A new account that was invited joins that workspace instead of getting
	// its own. Its address was just verified (email link or Google).
	if workspace, joined, err := joinInvited(ctx, q, user, account.Email); err != nil || joined {
		return workspace, err
	}
	label := account.Name
	if label == "" {
		label = strings.SplitN(account.Email, "@", 2)[0]
	}
	name := label + "'s workspace"
	if utf8.RuneCountInString(name) > 120 {
		name = string([]rune(name)[:120])
	}
	workspace, err := q.CreateSignupWorkspace(ctx, dbsql.CreateSignupWorkspaceParams{Name: name, Timezone: s.cfg.Timezone, CreatedVia: via})
	if err != nil {
		return "", err
	}
	if err := q.AddAdministrator(ctx, dbsql.AddAdministratorParams{WorkspaceID: workspace, UserID: user}); err != nil {
		return "", err
	}
	return workspace, q.AuditUser(ctx, dbsql.AuditUserParams{WorkspaceID: workspace, ActorID: auth.UUID(user), Action: "workspace.created_via_" + via})
}

// RequestReset emails a password reset link. Unknown or disabled addresses
// are ignored so the response reveals nothing.
func (s *Service) RequestReset(ctx context.Context, email string) error {
	if s.mailer == nil {
		return ErrMailUnavailable
	}
	email = NormalizeEmail(email)
	account, err := dbsql.New(s.pool).FindAccountByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && account.Disabled) {
		return nil
	}
	if err != nil {
		return err
	}
	token, ok, err := s.issue(ctx, account.ID, "reset", resetLifetime, "")
	if err != nil || !ok {
		return err
	}
	link := s.cfg.PublicURL + "/?reset=" + token
	body := "BrightFlow 비밀번호를 다시 설정하려면 아래 링크를 여세요. 링크는 1시간 동안 한 번만 쓸 수 있습니다.\n\n" +
		link + "\n\nTo reset your BrightFlow password, open the link above within one hour.\n\n" +
		"요청하지 않았다면 이 메일을 무시하세요. 비밀번호는 바뀌지 않습니다. / If you did not ask for this, ignore this email.\n"
	return s.deliver(ctx, email, "BrightFlow 비밀번호 재설정 / Reset your password", body)
}

// ConfirmReset sets a new password, ends every session of the account and
// marks the address verified (the link proved ownership).
func (s *Service) ConfirmReset(ctx context.Context, token, password string) error {
	if !validPassword(password) {
		return ErrPassword
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		link, err := q.ConsumeEmailToken(ctx, dbsql.ConsumeEmailTokenParams{TokenHash: digest(token), Purpose: "reset"})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLinkInvalid
		}
		if err != nil {
			return err
		}
		user := link.UserID
		if err := q.SetPassword(ctx, dbsql.SetPasswordParams{ID: user, PasswordHash: pgtype.Text{String: auth.Hash(password), Valid: true}}); err != nil {
			return err
		}
		if err := q.MarkEmailVerified(ctx, user); err != nil {
			return err
		}
		if _, err := s.ensureWorkspace(ctx, q, user, "signup"); err != nil && !errors.Is(err, ErrSuspended) {
			return err
		}
		return q.RevokeUserSessions(ctx, user)
	})
}

type Account struct {
	Email       string    `json:"email"`
	Name        string    `json:"name"`
	HasPassword bool      `json:"hasPassword"`
	Google      bool      `json:"google"`
	CreatedAt   time.Time `json:"createdAt"`
	// SharedWorkspaces counts workspaces with other members; they block deletion.
	SharedWorkspaces int `json:"sharedWorkspaces"`
	// The policy versions the account accepted last; empty if it never did.
	TermsVersion       string     `json:"termsVersion,omitempty"`
	PrivacyVersion     string     `json:"privacyVersion,omitempty"`
	PoliciesAcceptedAt *time.Time `json:"policiesAcceptedAt,omitempty"`
}

func (s *Service) Account(ctx context.Context, user string) (Account, error) {
	q := dbsql.New(s.pool)
	row, err := q.GetAccount(ctx, user)
	if err != nil {
		return Account{}, err
	}
	workspaces, err := q.AccountWorkspaces(ctx, user)
	if err != nil {
		return Account{}, err
	}
	out := Account{Email: row.Email, Name: row.Name, HasPassword: row.PasswordHash != "", Google: row.Google, CreatedAt: row.CreatedAt.Time,
		TermsVersion: row.TermsVersion, PrivacyVersion: row.PrivacyVersion}
	if row.AcceptedAt.Valid {
		out.PoliciesAcceptedAt = &row.AcceptedAt.Time
	}
	for _, w := range workspaces {
		if w.Members > 1 {
			out.SharedWorkspaces++
		}
	}
	return out, nil
}

func (s *Service) Rename(ctx context.Context, user, name string) error {
	name = cleanName(name)
	if name == "" {
		return ErrInvalidSignup
	}
	return dbsql.New(s.pool).UpdateAccountName(ctx, dbsql.UpdateAccountNameParams{ID: user, Name: name})
}

// ChangePassword requires the current password. Google-only accounts set a
// password through the reset link instead.
// ChangePassword sets a new password and ends every session of the account,
// including other browsers that may belong to someone who learned the old
// password. It returns a new session token for the caller's workspace.
func (s *Service) ChangePassword(ctx context.Context, user, workspace, current, next string) (string, error) {
	if !validPassword(next) {
		return "", ErrPassword
	}
	var session string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		row, err := q.GetAccount(ctx, user)
		if err != nil {
			return err
		}
		if row.PasswordHash == "" || !auth.Verify(current, row.PasswordHash) {
			return ErrWrongPassword
		}
		if err := q.SetPassword(ctx, dbsql.SetPasswordParams{ID: user, PasswordHash: pgtype.Text{String: auth.Hash(next), Valid: true}}); err != nil {
			return err
		}
		if err := q.RevokeUserSessions(ctx, user); err != nil {
			return err
		}
		session, err = s.store.StartSession(ctx, q, user, workspace)
		return err
	})
	return session, err
}

// Delete removes the account and every workspace it owns alone, with all of
// their workflows, executions, connections (and stored secrets) and events.
// Password accounts confirm with the password, Google-only accounts by typing
// their email address.
func (s *Service) Delete(ctx context.Context, user, password, confirm string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		row, err := q.GetAccount(ctx, user)
		if err != nil {
			return err
		}
		if row.PasswordHash != "" {
			if !auth.Verify(password, row.PasswordHash) {
				return ErrWrongPassword
			}
		} else if NormalizeEmail(confirm) != row.Email {
			return ErrConfirm
		}
		workspaces, err := q.AccountWorkspaces(ctx, user)
		if err != nil {
			return err
		}
		for _, w := range workspaces {
			if w.Members > 1 {
				return ErrSharedWorkspace
			}
		}
		for _, w := range workspaces {
			if err := DeleteWorkspace(ctx, q, w.WorkspaceID); err != nil {
				return fmt.Errorf("delete workspace: %w", err)
			}
		}
		if err := q.DetachAuditActor(ctx, auth.UUID(user)); err != nil {
			return err
		}
		// Work published or run in a workspace the account has left still
		// references it. Such an account is anonymised instead (ADR 0019); the
		// savepoint undoes the failed delete.
		err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error { return dbsql.New(sp).DeleteAccount(ctx, user) })
		if !isForeignKeyViolation(err) {
			return err
		}
		if err := q.DeleteAccountData(ctx, user); err != nil {
			return err
		}
		return q.AnonymizeAccount(ctx, user)
	})
}

func isForeignKeyViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23503"
}

// DeleteWorkspace removes a workspace and everything in it, in foreign-key order.
func DeleteWorkspace(ctx context.Context, q *dbsql.Queries, workspace string) error {
	for _, step := range []func(context.Context, string) error{
		q.DeleteWorkspaceTriggers, q.DeleteWorkspaceEvents, q.DeleteWorkspaceConnections,
		q.DeleteWorkspaceExecutionDetails, q.DeleteWorkspaceExecutions, q.DeleteWorkspaceWorkflows,
		q.DeleteWorkflowsOnly, q.DeleteWorkspaceRecords, q.DeleteWorkspaceRow,
	} {
		if err := step(ctx, workspace); err != nil {
			return err
		}
	}
	return nil
}
