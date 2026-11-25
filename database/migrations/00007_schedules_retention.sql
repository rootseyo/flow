-- +goose Up
-- An active schedule trigger. A workflow has at most one active trigger: a
-- polling subscription or a schedule.
CREATE TABLE schedule_subscriptions (
    workflow_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    version integer NOT NULL,
    node_id text NOT NULL,
    cron text NOT NULL,
    time_zone text NOT NULL,
    next_run_at timestamptz NOT NULL,
    last_run_at timestamptz,
    activated_by uuid NOT NULL REFERENCES users(id),
    activated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id, workflow_id, version) REFERENCES workflow_versions(workspace_id, workflow_id, version)
);
CREATE INDEX schedule_subscriptions_due ON schedule_subscriptions(next_run_at);
CREATE INDEX connector_writes_age ON connector_writes(created_at);
CREATE INDEX polling_runs_age ON polling_runs(finished_at);

-- +goose Down
DROP INDEX polling_runs_age;
DROP INDEX connector_writes_age;
DROP TABLE schedule_subscriptions;
