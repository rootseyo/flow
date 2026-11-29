-- +goose Up
-- Linking Google to an existing account and changing the email address (ADR 0020).

-- A pending Google authorization started from account settings links the
-- returning subject to this account instead of signing in.
ALTER TABLE sso_logins ADD COLUMN link_user_id uuid REFERENCES users(id) ON DELETE CASCADE;

-- An email change link carries the new address; opening it proves the new mailbox.
ALTER TABLE email_tokens ADD COLUMN new_email text;
ALTER TABLE email_tokens DROP CONSTRAINT email_tokens_purpose_check;
ALTER TABLE email_tokens ADD CONSTRAINT email_tokens_purpose_check CHECK (purpose IN ('verify', 'reset', 'email_change'));

-- +goose Down
DELETE FROM email_tokens WHERE purpose = 'email_change';
ALTER TABLE email_tokens DROP CONSTRAINT email_tokens_purpose_check;
ALTER TABLE email_tokens ADD CONSTRAINT email_tokens_purpose_check CHECK (purpose IN ('verify', 'reset'));
ALTER TABLE email_tokens DROP COLUMN new_email;
DELETE FROM sso_logins WHERE link_user_id IS NOT NULL;
ALTER TABLE sso_logins DROP COLUMN link_user_id;
