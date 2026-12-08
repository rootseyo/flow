package accounts

import (
	"context"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
)

// PoliciesPending reports whether the signed-in account must accept the
// published terms and privacy policy before it can use the service: the
// versions it accepted differ from the published ones (terms article 3(2),
// privacy policy section 11). Nothing is pending while no terms are published.
func (s *Service) PoliciesPending(id auth.Identity) bool {
	if s == nil || s.cfg.TermsVersion == "" {
		return false
	}
	return id.TermsVersion != s.cfg.TermsVersion || id.PrivacyVersion != s.cfg.PrivacyVersion
}

// AcceptPolicies records that the account accepted the published versions.
// The versions the user saw must still be the published ones, so a change
// published while the consent screen was open is not accepted unseen.
func (s *Service) AcceptPolicies(ctx context.Context, id auth.Identity, terms, privacy string) error {
	if s.cfg.TermsVersion == "" || terms != s.cfg.TermsVersion || privacy != s.cfg.PrivacyVersion {
		return ErrPolicies
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.AcceptPolicies(ctx, dbsql.AcceptPoliciesParams{ID: id.UserID, TermsVersion: terms, PrivacyVersion: privacy}); err != nil {
			return err
		}
		return q.AuditUser(ctx, dbsql.AuditUserParams{WorkspaceID: id.WorkspaceID, ActorID: auth.UUID(id.UserID), Action: "account.policies_accepted"})
	})
}
