-- +goose Up
-- Password sign-ins finish with a six-digit code emailed to the account. The
-- challenge identifies the attempt to the browser; the code is stored only as
-- a hash bound to the challenge, so a database copy cannot reveal it, and an
-- attempt ends after five wrong codes or ten minutes.
CREATE TABLE login_codes (
    challenge_hash bytea PRIMARY KEY CHECK (length(challenge_hash) = 32),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE,
    code_hash bytea NOT NULL CHECK (length(code_hash) = 32),
    attempts integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX login_codes_user ON login_codes (user_id, created_at);
CREATE INDEX login_codes_expiry ON login_codes (expires_at);

-- +goose Down
DROP TABLE login_codes;
