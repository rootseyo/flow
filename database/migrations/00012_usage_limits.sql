-- +goose Up
-- Per-workspace usage limits for hosted operation (ADR 0017). Executions are
-- counted per calendar month in the workspace time zone; the counter is kept
-- separately from workflow_executions so that retention does not reset it.
CREATE TABLE workspace_usage (
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    period date NOT NULL,
    executions integer NOT NULL DEFAULT 0 CHECK (executions >= 0),
    PRIMARY KEY (workspace_id, period)
);
ALTER TABLE event_deliveries DROP CONSTRAINT event_deliveries_suppressed_check;
ALTER TABLE event_deliveries ADD CONSTRAINT event_deliveries_suppressed_check
    CHECK (suppressed IN ('', 'self_caused', 'loop_limit', 'execution_limit'));

-- +goose Down
DELETE FROM event_deliveries WHERE suppressed = 'execution_limit';
ALTER TABLE event_deliveries DROP CONSTRAINT event_deliveries_suppressed_check;
ALTER TABLE event_deliveries ADD CONSTRAINT event_deliveries_suppressed_check
    CHECK (suppressed IN ('', 'self_caused', 'loop_limit'));
DROP TABLE workspace_usage;
