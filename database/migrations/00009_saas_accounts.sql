-- +goose Up
-- Hosted (SaaS) operation: Bright SSO accounts, one workspace per sign-up,
-- operator suspension and account deactivation.

-- SSO accounts have no local password, and their email is unverified, so it
-- must not collide with or be merged into a local account.
ALTER TABLE users ALTER COLUMN password_hash DROP NOT NULL;
ALTER TABLE users DROP CONSTRAINT users_email_key;
CREATE UNIQUE INDEX users_local_email ON users(email) WHERE password_hash IS NOT NULL;
ALTER TABLE users
    ADD COLUMN name text NOT NULL DEFAULT '',
    ADD COLUMN disabled_at timestamptz,
    ADD COLUMN last_login_at timestamptz;

-- The SSO subject is the only identifier used to recognise a returning user.
CREATE TABLE user_identities (
    provider text NOT NULL,
    subject text NOT NULL,
    user_id uuid NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, subject)
);

ALTER TABLE workspaces
    ADD COLUMN suspended_at timestamptz,
    ADD COLUMN suspended_reason text NOT NULL DEFAULT '',
    ADD COLUMN created_via text NOT NULL DEFAULT 'setup' CHECK (created_via IN ('setup', 'sso'));
CREATE INDEX workspaces_created ON workspaces(created_at DESC, id DESC);

-- Pending SSO logins. The state is looked up by hash and bound to the
-- browser by a cookie nonce; rows are consumed once and expire quickly.
CREATE TABLE sso_logins (
    state_hash bytea PRIMARY KEY,
    binding_hash bytea NOT NULL,
    verifier text NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX sso_logins_expires ON sso_logins(expires_at);

-- Operator actions have no BrightFlow user as actor.
ALTER TABLE audit_logs ALTER COLUMN actor_id DROP NOT NULL;
ALTER TABLE audit_logs
    ADD COLUMN actor text NOT NULL DEFAULT 'user' CHECK (actor IN ('user', 'operator')),
    ADD COLUMN detail jsonb NOT NULL DEFAULT '{}';

-- +goose Down
DELETE FROM audit_logs WHERE actor_id IS NULL;
ALTER TABLE audit_logs DROP COLUMN detail, DROP COLUMN actor;
ALTER TABLE audit_logs ALTER COLUMN actor_id SET NOT NULL;
DROP TABLE sso_logins;
DROP INDEX workspaces_created;
ALTER TABLE workspaces DROP COLUMN created_via, DROP COLUMN suspended_reason, DROP COLUMN suspended_at;
DROP TABLE user_identities;
ALTER TABLE users DROP COLUMN last_login_at, DROP COLUMN disabled_at, DROP COLUMN name;
DROP INDEX users_local_email;
-- Rolling back requires that no SSO-only accounts remain.
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE (email);
ALTER TABLE users ALTER COLUMN password_hash SET NOT NULL;
