# 0013. Cron schedules as events, and retention of operational history

Accepted 2026-11-25.

`core.schedule` is a core trigger configured with a standard five-field cron expression or descriptor (robfig/cron v3, `@hourly`, `@every 30m`) and an IANA time zone. Runs must be at least one minute apart. Activation stores `schedule_subscriptions` with the next run time; a workflow has exactly one active trigger, so activating a schedule removes a polling subscription and vice versa. Schedules need no credential key and work when polling is disabled.

A River periodic job (every 15 s) claims due schedules with `FOR UPDATE SKIP LOCKED`. Each tick becomes a normalized event (`source = schedule`, `type = schedule.tick`, key `schedule:{workflow}:{tick µs}`) and starts the execution in the same transaction, so concurrent dispatchers and retries start one run per tick. Ticks missed while BrightFlow was stopped are not replayed: the most recent due tick runs once and the schedule moves to the next future time. Delays of up to the dispatch period (15 s) are expected.

A daily retention job deletes normalized events older than `BRIGHTFLOW_EVENT_RETENTION_DAYS` (default 90, minimum 31 so that deduplication keys outlive the 30-day checkpoint reset window), the matching write records, polling runs after 30 days and usage counters after 400 days. Executions keep their results; their `event_id` becomes NULL.
