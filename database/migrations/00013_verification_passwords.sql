-- +goose Up
-- A verification link carries the password chosen by the sign-up that asked
-- for it, so that verifying applies that password and not the one of an
-- earlier, unverified sign-up for the same address (account pre-hijacking).
ALTER TABLE email_tokens ADD COLUMN password_hash text;

-- +goose Down
ALTER TABLE email_tokens DROP COLUMN password_hash;
