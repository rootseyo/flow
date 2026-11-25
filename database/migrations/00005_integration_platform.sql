-- +goose Up
-- Connections become connector-neutral and track health. Existing Jira rows keep working.
ALTER TABLE connections DROP CONSTRAINT connections_auth_type_check;
ALTER TABLE connections
    ADD CONSTRAINT connections_auth_type_check
        CHECK (auth_type IN ('api_token', 'scoped_token', 'service_account', 'oauth_client_credentials')),
    ADD COLUMN connector text NOT NULL DEFAULT 'jira' CHECK (connector IN ('jira')),
    ADD COLUMN client_id text NOT NULL DEFAULT '',
    ADD COLUMN event_mode text NOT NULL DEFAULT 'polling' CHECK (event_mode IN ('polling', 'webhook', 'hybrid')),
    ADD COLUMN status text NOT NULL DEFAULT 'CONFIGURATION_REQUIRED' CHECK (status IN (
        'CONNECTED', 'DISCONNECTED', 'AUTHENTICATION_FAILED', 'PERMISSION_DENIED', 'TOKEN_EXPIRED',
        'RATE_LIMITED', 'UNREACHABLE', 'CONFIGURATION_REQUIRED')),
    ADD COLUMN account_time_zone text NOT NULL DEFAULT '',
    ADD COLUMN last_tested_at timestamptz,
    ADD COLUMN last_success_at timestamptz,
    ADD COLUMN last_error text NOT NULL DEFAULT '',
    ADD COLUMN rate_limited_until timestamptz,
    ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();

-- Access tokens obtained with client credentials. The row lock serialises token requests across processes.
CREATE TABLE oauth_tokens (
    connection_id uuid PRIMARY KEY REFERENCES connections(id) ON DELETE CASCADE,
    key_version integer NOT NULL DEFAULT 0,
    ciphertext bytea,
    scope text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL DEFAULT 'epoch',
    obtained_at timestamptz
);

-- One shared stream per connection and JQL scope; workflows subscribe to it.
CREATE TABLE polling_streams (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id),
    connection_id uuid NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
    scope_jql text NOT NULL,
    interval_seconds integer NOT NULL CHECK (interval_seconds BETWEEN 30 AND 86400),
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'failing')),
    started_at timestamptz NOT NULL DEFAULT now(),
    checkpoint timestamptz,
    next_poll_at timestamptz NOT NULL DEFAULT now(),
    last_poll_at timestamptz,
    last_success_at timestamptz,
    last_error text NOT NULL DEFAULT '',
    consecutive_failures integer NOT NULL DEFAULT 0,
    lease_token uuid,
    lease_until timestamptz,
    events_detected bigint NOT NULL DEFAULT 0,
    api_requests bigint NOT NULL DEFAULT 0,
    failed_requests bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (connection_id, scope_jql)
);
CREATE INDEX polling_streams_due ON polling_streams(next_poll_at) WHERE status <> 'paused';

-- An active workflow trigger. One per workflow, pinned to a published version.
CREATE TABLE polling_subscriptions (
    workflow_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    version integer NOT NULL,
    stream_id uuid NOT NULL REFERENCES polling_streams(id) ON DELETE CASCADE,
    node_id text NOT NULL,
    event_types text[] NOT NULL,
    fields text[] NOT NULL DEFAULT '{}',
    interval_seconds integer NOT NULL,
    -- Events that occurred before this point are not delivered to the workflow,
    -- even when the shared stream observes them.
    starts_at timestamptz NOT NULL DEFAULT now(),
    activated_by uuid NOT NULL REFERENCES users(id),
    activated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id, workflow_id, version) REFERENCES workflow_versions(workspace_id, workflow_id, version)
);
CREATE INDEX polling_subscriptions_stream ON polling_subscriptions(stream_id);

CREATE TABLE polling_runs (
    id bigserial PRIMARY KEY,
    stream_id uuid NOT NULL REFERENCES polling_streams(id) ON DELETE CASCADE,
    started_at timestamptz NOT NULL,
    finished_at timestamptz NOT NULL DEFAULT now(),
    window_start timestamptz NOT NULL,
    window_end timestamptz NOT NULL,
    status text NOT NULL CHECK (status IN ('succeeded', 'failed', 'truncated')),
    issues integer NOT NULL DEFAULT 0,
    events integer NOT NULL DEFAULT 0,
    requests integer NOT NULL DEFAULT 0,
    error text NOT NULL DEFAULT ''
);
CREATE INDEX polling_runs_recent ON polling_runs(stream_id, id DESC);

CREATE TABLE resource_snapshots (
    stream_id uuid NOT NULL REFERENCES polling_streams(id) ON DELETE CASCADE,
    resource_id text NOT NULL,
    resource_key text NOT NULL,
    updated_at timestamptz NOT NULL,
    fields jsonb NOT NULL,
    PRIMARY KEY (stream_id, resource_id)
);

-- Unified event envelope. The unique key deduplicates across polls and, later, webhooks.
CREATE TABLE normalized_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id),
    connection_id uuid REFERENCES connections(id) ON DELETE SET NULL,
    connector text NOT NULL,
    source text NOT NULL CHECK (source IN ('webhook', 'polling', 'schedule', 'manual', 'internal')),
    type text NOT NULL,
    resource_id text NOT NULL DEFAULT '',
    resource_key text NOT NULL DEFAULT '',
    occurred_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    deduplication_key text NOT NULL,
    correlation_id uuid NOT NULL DEFAULT gen_random_uuid(),
    payload json NOT NULL,
    changes json NOT NULL DEFAULT '[]',
    UNIQUE (workspace_id, deduplication_key)
);
CREATE INDEX normalized_events_recent ON normalized_events(workspace_id, received_at DESC);

CREATE TABLE event_deliveries (
    event_id uuid NOT NULL REFERENCES normalized_events(id) ON DELETE CASCADE,
    workflow_id uuid NOT NULL,
    execution_id uuid NOT NULL REFERENCES workflow_executions(id),
    PRIMARY KEY (event_id, workflow_id)
);

CREATE TABLE api_request_metrics (
    connection_id uuid NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
    bucket timestamptz NOT NULL,
    kind text NOT NULL CHECK (kind IN ('polling', 'action', 'auth', 'test', 'metadata')),
    requests bigint NOT NULL DEFAULT 0,
    failures bigint NOT NULL DEFAULT 0,
    rate_limited bigint NOT NULL DEFAULT 0,
    total_ms bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (connection_id, bucket, kind)
);

-- Event-triggered executions record their source event.
ALTER TABLE workflow_executions ADD COLUMN event_id uuid REFERENCES normalized_events(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE workflow_executions DROP COLUMN event_id;
DROP TABLE api_request_metrics, event_deliveries, normalized_events, resource_snapshots, polling_runs,
    polling_subscriptions, polling_streams, oauth_tokens;
ALTER TABLE connections DROP CONSTRAINT connections_auth_type_check;
ALTER TABLE connections
    DROP COLUMN connector, DROP COLUMN client_id, DROP COLUMN event_mode, DROP COLUMN status,
    DROP COLUMN account_time_zone, DROP COLUMN last_tested_at, DROP COLUMN last_success_at,
    DROP COLUMN last_error, DROP COLUMN rate_limited_until, DROP COLUMN updated_at;
DELETE FROM connections WHERE auth_type = 'oauth_client_credentials';
ALTER TABLE connections ADD CONSTRAINT connections_auth_type_check
    CHECK (auth_type IN ('api_token', 'scoped_token', 'service_account'));
