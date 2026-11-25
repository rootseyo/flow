# 0010. Event deduplication and idempotent job registration

Accepted 2026-11-25.

Deduplication is a PostgreSQL unique constraint on `(workspace_id, deduplication_key)`; inserts use `ON CONFLICT DO NOTHING` and only newly inserted events are routed. Keys are deterministic and source-independent:

- `jira:{tenant}:issue:{issueId}:created`
- `jira:{tenant}:issue:{issueId}:updated:{updated epoch ms}`
- `jira:{tenant}:issue:{issueId}:transitioned:{updated epoch ms}`

`tenant` is the cloud ID (or site host for internal API-token connections). Issue IDs are used, never keys, because keys change when issues move. Jira's `updated` timestamp has millisecond precision and identifies the resource version, so overlapping windows, retries and (later) a webhook for the same change produce the same key, while distinct changes keep distinct keys. When changelog-based events are added, the changelog ID will be preferred.

Routing is a second, separate layer: `event_deliveries` has a primary key on `(event_id, workflow_id)` and is written in the same transaction as the execution and its River job, so an event starts each subscribed workflow at most once even if routing is retried. Duplicate external *actions* are a third layer (idempotency keys on write nodes), to be designed with Jira action nodes.

Retention of `normalized_events` is not yet bounded; a retention job will keep keys at least as long as the longest overlap or reset window.
