# 0009. Shared polling streams with leases and atomic checkpoints

Accepted 2026-11-25.

A stream is keyed by connection and JQL scope. Activating a workflow (a published version containing a `jira.trigger`) upserts the stream and a subscription; the stream polls at the shortest subscribed interval and pauses when no subscriptions remain. Workflows never poll individually. Streams are never shared across connections, so data never crosses permission boundaries.

A periodic River job (every 10 s) leases due streams with `FOR UPDATE SKIP LOCKED` and enqueues poll jobs in the same transaction. A lease token makes the poll exclusive and expires after five minutes, so a crashed poller's stream is picked up again. A poll:

1. fixes the window end at start and begins at checkpoint − overlap (2 min) to tolerate search-index delay;
2. builds the JQL window in the connection account's time zone with minute precision, widened to whole minutes, ordered by `updated, key`;
3. reads pages with `nextPageToken` up to 20 pages; if truncated, the checkpoint advances to the last issue read and the next run starts immediately;
4. commits events, snapshots, routed executions, the new checkpoint and a run record in one transaction, after re-checking the lease.

Any failure — including a later page failing — commits nothing; the checkpoint is unchanged, the failure is recorded and the stream backs off exponentially with jitter (or by `Retry-After` if longer). A 429 also pauses every stream of the connection until `Retry-After`. Per-stream counters and `polling_runs` feed the Event sources page; `api_request_metrics` feeds API usage.

Initial sync defaults to "start from now". "Process changes since a date" (≤ 30 days) needs explicit confirmation, rewinds the stream, forgets its snapshots, and is allowed only when no other workflow uses the scope, because rewinding a shared stream cannot replay already-recorded events to one subscriber. Checkpoint resets are administrator-only and require confirmation.

Known limitations: snapshot comparison reports the net change between polls; intermediate values need the changelog API (planned); deletions and comment events are not detected.
