-- +goose Up
-- One row per side-effecting node of an execution. The idempotency key is sent
-- to or recorded in the external system so that a retried attempt can be
-- reconciled instead of blindly repeated.
CREATE TABLE workflow_action_attempts (
    execution_id uuid NOT NULL REFERENCES workflow_executions(id),
    position integer NOT NULL CHECK (position >= 0),
    node_id text NOT NULL,
    idempotency_key text NOT NULL UNIQUE,
    request json NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'uncertain', 'succeeded', 'failed')),
    attempts integer NOT NULL DEFAULT 0,
    last_error text NOT NULL DEFAULT '',
    response json,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (execution_id, position)
);

-- Resource versions produced by BrightFlow's own writes, used to recognise the
-- resulting changes when they are polled back (loop prevention).
CREATE TABLE connector_writes (
    connection_id uuid NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
    resource_id text NOT NULL,
    resource_updated_at timestamptz NOT NULL,
    execution_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (connection_id, resource_id, resource_updated_at)
);

ALTER TABLE normalized_events
    ADD COLUMN origin text NOT NULL DEFAULT 'external' CHECK (origin IN ('external', 'brightflow'));

-- A delivery is either an execution or a recorded decision not to start one.
ALTER TABLE event_deliveries
    ALTER COLUMN execution_id DROP NOT NULL,
    ADD COLUMN suppressed text NOT NULL DEFAULT '' CHECK (suppressed IN ('', 'self_caused', 'loop_limit')),
    ADD COLUMN created_at timestamptz NOT NULL DEFAULT now(),
    ADD CONSTRAINT event_deliveries_outcome CHECK ((execution_id IS NULL) <> (suppressed = ''));
CREATE INDEX event_deliveries_recent ON event_deliveries(workflow_id, created_at);

ALTER TABLE polling_subscriptions ADD COLUMN include_self boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE polling_subscriptions DROP COLUMN include_self;
DROP INDEX event_deliveries_recent;
DELETE FROM event_deliveries WHERE execution_id IS NULL;
ALTER TABLE event_deliveries DROP CONSTRAINT event_deliveries_outcome,
    DROP COLUMN suppressed, DROP COLUMN created_at,
    ALTER COLUMN execution_id SET NOT NULL;
ALTER TABLE normalized_events DROP COLUMN origin;
DROP TABLE connector_writes, workflow_action_attempts;
