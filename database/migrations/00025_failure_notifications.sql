-- +goose Up
-- Failure notification settings and delivery cursor per workspace (ADR 0024).
-- A workspace without a row uses the defaults: notifications on, and only
-- failures after the row is first created are reported.
CREATE TABLE workspace_notifications (
    workspace_id uuid PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    failure_email boolean NOT NULL DEFAULT true,
    -- Failures finished at or before this instant have been reported.
    failures_reported_until timestamptz NOT NULL DEFAULT now(),
    last_sent_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX workflow_executions_failed ON workflow_executions(finished_at) WHERE status = 'failed';

-- +goose Down
DROP INDEX workflow_executions_failed;
DROP TABLE workspace_notifications;
