# 0017. Per-workspace usage limits and database backups

Accepted 2026-11-28.

## Context

app.brightnetworks.kr is a multi-tenant SaaS on a single Raspberry Pi (ADR 0014, 0015). Before sign-up opens, one
workspace must not be able to exhaust the host, and the database must be recoverable. Pricing plans are not decided,
so limits must be adjustable without code changes. The polling interval already has an installation minimum
(`BRIGHTFLOW_MIN_POLL_INTERVAL`).

## Decision

**Three limits, the same for every workspace, read from the environment.** `BRIGHTFLOW_LIMIT_CONNECTIONS`,
`BRIGHTFLOW_LIMIT_ACTIVE_WORKFLOWS` and `BRIGHTFLOW_LIMIT_MONTHLY_EXECUTIONS`; unset or 0 means unlimited, so existing
installations are unchanged. The hosted Compose overlay sets defaults (20 connections, 20 active workflows, 10,000
executions per month). The number of workflows is not limited because workflows cannot be deleted yet, and drafts
cost nothing while inactive.

**Checks run in the transaction that creates the resource.** Connection creation and workflow activation lock the
workspace row (`FOR NO KEY UPDATE`, which does not block foreign-key inserts) and count, so concurrent requests cannot
both take the last slot. Re-activating an active workflow and updating a connection are not new resources.

**Executions are counted in `workspace_usage`, per calendar month in the workspace time zone** (migration 00012). A
conditional upsert (`… DO UPDATE … WHERE executions < limit RETURNING`) reserves one execution atomically in the same
transaction that inserts the execution and its River job. The counter is separate from `workflow_executions` so that
retention never resets it, and it counts even when unlimited so usage can be shown.

**What happens at the limit.**

- Manual runs, connection creation and activation are refused with HTTP 403 and a stable code:
  `execution_limit_reached`, `connection_limit_reached`, `active_workflow_limit_reached`.
- Routed events and schedule ticks are not started. They are recorded as suppressed deliveries with the reason
  `execution_limit`, like loop-limit suppressions, so the poll checkpoint and the schedule still advance and nothing
  is replayed later. Suppressed events are not delivered when the next month starts.

**Usage is visible.** `GET /api/v1/workspace/usage` returns the limits and current counts; the System health page
shows them.

**Backups use `pg_dump` from the host.** `scripts/backup-db.sh` writes a custom-format dump (mode 0600) through the
Compose `postgres` service, checks it with `pg_restore --list` and deletes dumps older than 14 days.
`scripts/restore-db.sh` stops the application, restores with `--clean --single-transaction` and starts it again. A
host cron job runs the backup. The dump holds connection secrets encrypted with the credential key; the key is not in
the dump and must be kept separately.

## Consequences

- Per-workspace overrides (plans, operator adjustments in the admin console) are a follow-up: a column per limit on
  `workspaces`, with NULL meaning the installation default.
- Off-host copies of the dumps are not automated; until they are, a failure of the Pi's storage loses the backups too.
- Events suppressed at the limit are lost for that workflow; the Event sources page counts them.
