-- +goose Up
-- BrightFlow manages its own accounts in hosted operation: email sign-up with
-- verification, password reset and Google sign-in. Bright SSO is no longer used.

-- Every account's email is now verified (by link or by Google), so it is unique
-- across all accounts, not only password accounts.
DROP INDEX users_local_email;
CREATE UNIQUE INDEX users_email ON users(email);
ALTER TABLE users
    ADD COLUMN email_verified_at timestamptz,
    ADD COLUMN terms_version text NOT NULL DEFAULT '',
    ADD COLUMN privacy_version text NOT NULL DEFAULT '',
    ADD COLUMN accepted_at timestamptz;
-- Accounts created by first-run setup were entered by the operator.
UPDATE users SET email_verified_at = created_at WHERE password_hash IS NOT NULL;

-- One-time links sent by email. Only the hash is stored.
CREATE TABLE email_tokens (
    token_hash bytea PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    purpose text NOT NULL CHECK (purpose IN ('verify', 'reset')),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz
);
CREATE INDEX email_tokens_user ON email_tokens(user_id, purpose, created_at DESC);

-- Pending OAuth sign-ins (Google) reuse the SSO login table and add the OIDC nonce.
-- accepted records that the terms box was ticked before a Google sign-up.
ALTER TABLE sso_logins ADD COLUMN nonce text NOT NULL DEFAULT '', ADD COLUMN accepted boolean NOT NULL DEFAULT false;

ALTER TABLE workspaces DROP CONSTRAINT workspaces_created_via_check;
ALTER TABLE workspaces ADD CONSTRAINT workspaces_created_via_check CHECK (created_via IN ('setup', 'sso', 'signup', 'google'));

-- +goose Down
ALTER TABLE workspaces DROP CONSTRAINT workspaces_created_via_check;
UPDATE workspaces SET created_via = 'sso' WHERE created_via IN ('signup', 'google');
ALTER TABLE workspaces ADD CONSTRAINT workspaces_created_via_check CHECK (created_via IN ('setup', 'sso'));
ALTER TABLE sso_logins DROP COLUMN accepted, DROP COLUMN nonce;
DROP TABLE email_tokens;
ALTER TABLE users DROP COLUMN accepted_at, DROP COLUMN privacy_version, DROP COLUMN terms_version, DROP COLUMN email_verified_at;
DROP INDEX users_email;
CREATE UNIQUE INDEX users_local_email ON users(email) WHERE password_hash IS NOT NULL;
