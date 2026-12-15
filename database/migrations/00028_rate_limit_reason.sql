-- +goose Up
-- Jira rate-limit details (ADR 0027): which limit paused the connection, and
-- when Jira last reported that little quota remains.
ALTER TABLE connections
    ADD COLUMN rate_limit_reason text NOT NULL DEFAULT '' CHECK (length(rate_limit_reason) <= 64),
    ADD COLUMN near_limit_at timestamptz;

-- +goose Down
ALTER TABLE connections DROP COLUMN near_limit_at, DROP COLUMN rate_limit_reason;
