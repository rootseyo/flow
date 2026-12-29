-- name: UpsertPollingStream :one
INSERT INTO polling_streams (workspace_id, connection_id, scope_jql, interval_seconds, started_at, next_poll_at)
VALUES ($1, $2, $3, $4, $5, now())
ON CONFLICT (connection_id, scope_jql) DO UPDATE SET
    interval_seconds = LEAST(polling_streams.interval_seconds, EXCLUDED.interval_seconds),
    started_at = LEAST(polling_streams.started_at, EXCLUDED.started_at),
    checkpoint = CASE WHEN EXCLUDED.started_at < polling_streams.started_at
        THEN LEAST(polling_streams.checkpoint, EXCLUDED.started_at) ELSE polling_streams.checkpoint END,
    status = CASE WHEN polling_streams.status = 'paused' THEN 'active' ELSE polling_streams.status END,
    next_poll_at = LEAST(polling_streams.next_poll_at, now() + make_interval(secs => EXCLUDED.interval_seconds))
RETURNING *;

-- name: UpsertPollingSubscription :exec
INSERT INTO polling_subscriptions (workflow_id, workspace_id, version, stream_id, node_id, event_types, fields, interval_seconds, starts_at, activated_by, include_self)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (workflow_id) DO UPDATE SET
    version = EXCLUDED.version, stream_id = EXCLUDED.stream_id, node_id = EXCLUDED.node_id,
    event_types = EXCLUDED.event_types, fields = EXCLUDED.fields, interval_seconds = EXCLUDED.interval_seconds,
    starts_at = EXCLUDED.starts_at, activated_by = EXCLUDED.activated_by, activated_at = now(),
    include_self = EXCLUDED.include_self;

-- name: GetPollingSubscription :one
SELECT s.*, p.connection_id, p.scope_jql FROM polling_subscriptions s
JOIN polling_streams p ON p.id = s.stream_id
WHERE s.workspace_id = $1 AND s.workflow_id = $2;

-- name: DeletePollingSubscription :execrows
DELETE FROM polling_subscriptions WHERE workspace_id = $1 AND workflow_id = $2;

-- name: RefreshStreamInterval :exec
-- Recompute the shared interval from the remaining subscriptions and pause idle streams.
UPDATE polling_streams p SET
    interval_seconds = coalesce((SELECT min(interval_seconds) FROM polling_subscriptions s WHERE s.stream_id = p.id), p.interval_seconds),
    status = CASE WHEN EXISTS (SELECT 1 FROM polling_subscriptions s WHERE s.stream_id = p.id) THEN p.status ELSE 'paused' END
WHERE p.id = $1;

-- name: ClaimDueStreams :many
-- Lease due streams so that only one poller works on a stream at a time.
UPDATE polling_streams p SET lease_token = gen_random_uuid(), lease_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE p.id IN (
    SELECT s.id FROM polling_streams s JOIN connections c ON c.id = s.connection_id
    WHERE s.status <> 'paused' AND s.next_poll_at <= now()
      AND (s.lease_until IS NULL OR s.lease_until < now())
      AND (c.rate_limited_until IS NULL OR c.rate_limited_until < now())
      AND EXISTS (SELECT 1 FROM polling_subscriptions x WHERE x.stream_id = s.id)
      AND NOT EXISTS (SELECT 1 FROM workspaces w WHERE w.id = s.workspace_id AND w.suspended_at IS NOT NULL)
    ORDER BY s.next_poll_at LIMIT sqlc.arg(max_streams)::int
    FOR UPDATE OF s SKIP LOCKED)
RETURNING p.id, p.lease_token;

-- name: GetLeasedStream :one
SELECT p.*, c.workspace_id AS connection_workspace_id, c.account_time_zone
FROM polling_streams p JOIN connections c ON c.id = p.connection_id
WHERE p.id = $1 AND p.lease_token = $2 AND p.lease_until > now();

-- name: LockLeasedStream :one
SELECT id FROM polling_streams WHERE id = $1 AND lease_token = $2 FOR UPDATE;

-- name: StreamFields :many
SELECT DISTINCT unnest(fields)::text AS field FROM polling_subscriptions WHERE stream_id = $1;

-- name: CompletePoll :exec
UPDATE polling_streams SET
    checkpoint = sqlc.arg(checkpoint)::timestamptz,
    last_poll_at = now(), last_success_at = now(), last_error = '', consecutive_failures = 0,
    status = CASE WHEN status = 'paused' THEN status ELSE 'active' END,
    next_poll_at = now() + make_interval(secs => sqlc.arg(delay_seconds)::int),
    lease_token = NULL, lease_until = NULL,
    events_detected = events_detected + sqlc.arg(events)::bigint,
    api_requests = api_requests + sqlc.arg(requests)::bigint
WHERE id = $1 AND lease_token = $2;

-- name: FailPoll :exec
UPDATE polling_streams SET
    last_poll_at = now(), last_error = sqlc.arg(last_error)::text,
    consecutive_failures = consecutive_failures + 1,
    status = CASE WHEN status = 'paused' THEN status ELSE 'failing' END,
    next_poll_at = now() + make_interval(secs => sqlc.arg(delay_seconds)::int),
    lease_token = NULL, lease_until = NULL,
    api_requests = api_requests + sqlc.arg(requests)::bigint,
    failed_requests = failed_requests + 1
WHERE id = $1 AND lease_token = $2;

-- name: InsertPollingRun :exec
INSERT INTO polling_runs (stream_id, started_at, window_start, window_end, status, issues, events, requests, error)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: GetSnapshots :many
SELECT * FROM resource_snapshots WHERE stream_id = $1 AND resource_id = ANY(sqlc.arg(resource_ids)::text[]);

-- name: UpsertSnapshot :exec
INSERT INTO resource_snapshots (stream_id, resource_id, resource_key, updated_at, fields)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (stream_id, resource_id) DO UPDATE SET
    resource_key = EXCLUDED.resource_key, updated_at = EXCLUDED.updated_at, fields = EXCLUDED.fields, retrieved_at = now()
WHERE resource_snapshots.updated_at <= EXCLUDED.updated_at;

-- name: InsertEvent :one
INSERT INTO normalized_events (workspace_id, connection_id, connector, source, type, resource_id, resource_key,
    occurred_at, deduplication_key, payload, changes, origin)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (workspace_id, deduplication_key) DO NOTHING
RETURNING id, received_at, correlation_id;

-- name: StreamSubscriptions :many
SELECT * FROM polling_subscriptions WHERE stream_id = $1;

-- name: InsertEventDelivery :execrows
INSERT INTO event_deliveries (event_id, workflow_id, execution_id, suppressed) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: RecentResourceRuns :one
-- Executions a workflow started for one resource within the loop window.
SELECT count(*)::int FROM event_deliveries d JOIN normalized_events e ON e.id = d.event_id
WHERE d.workflow_id = $1 AND d.execution_id IS NOT NULL AND e.connection_id = $2 AND e.resource_id = $3
  AND d.created_at > now() - make_interval(secs => sqlc.arg(window_seconds)::int);

-- name: IsOwnWrite :one
SELECT EXISTS (SELECT 1 FROM connector_writes WHERE connection_id = $1 AND resource_id = $2 AND resource_updated_at = $3);

-- name: RecordConnectorWrite :exec
INSERT INTO connector_writes (connection_id, resource_id, resource_updated_at, execution_id)
VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: ListPollingStreams :many
SELECT p.id, p.connection_id, c.name AS connection_name, p.scope_jql, p.interval_seconds, p.status, p.started_at,
    p.checkpoint, p.next_poll_at, p.last_poll_at, p.last_success_at, p.last_error, p.consecutive_failures,
    p.events_detected, p.api_requests, p.failed_requests,
    (SELECT count(*) FROM polling_subscriptions s WHERE s.stream_id = p.id)::int AS subscriptions
FROM polling_streams p JOIN connections c ON c.id = p.connection_id
WHERE p.workspace_id = $1 ORDER BY c.name, p.created_at LIMIT 200;

-- name: ListPollingRuns :many
SELECT r.* FROM polling_runs r JOIN polling_streams p ON p.id = r.stream_id
WHERE p.workspace_id = $1 AND r.stream_id = $2 ORDER BY r.id DESC LIMIT 50;

-- name: SetStreamStatus :execrows
UPDATE polling_streams SET status = sqlc.arg(status)::text,
    next_poll_at = CASE WHEN sqlc.arg(status)::text = 'active' THEN now() ELSE next_poll_at END
WHERE workspace_id = $1 AND id = $2;

-- name: PollStreamNow :execrows
UPDATE polling_streams SET next_poll_at = now() WHERE workspace_id = $1 AND id = $2 AND status <> 'paused';

-- name: ResetStreamCheckpoint :execrows
-- Moves the checkpoint and forgets snapshots so changes after the new point are reported again.
WITH stream AS (
    UPDATE polling_streams SET checkpoint = sqlc.arg(checkpoint)::timestamptz,
        started_at = sqlc.arg(checkpoint)::timestamptz, next_poll_at = now()
    WHERE workspace_id = $1 AND id = $2 RETURNING id
)
DELETE FROM resource_snapshots WHERE stream_id IN (SELECT id FROM stream);

-- name: StreamExists :one
SELECT EXISTS (SELECT 1 FROM polling_streams WHERE workspace_id = $1 AND id = $2);

-- name: ListEvents :many
SELECT e.*, (SELECT count(*) FROM event_deliveries d WHERE d.event_id = e.id AND d.execution_id IS NOT NULL)::int AS deliveries,
    (SELECT count(*) FROM event_deliveries d WHERE d.event_id = e.id AND d.execution_id IS NULL)::int AS suppressed
FROM normalized_events e
WHERE e.workspace_id = $1 AND (sqlc.narg(connection_id)::uuid IS NULL OR e.connection_id = sqlc.narg(connection_id))
ORDER BY e.received_at DESC, e.id LIMIT 100;

-- name: CountOtherSubscriptions :one
SELECT count(*)::int FROM polling_subscriptions WHERE stream_id = $1 AND workflow_id <> $2;

-- name: DeleteStreamSnapshots :exec
DELETE FROM resource_snapshots WHERE stream_id = $1;
