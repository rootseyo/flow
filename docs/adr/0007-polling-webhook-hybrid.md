# 0007. Polling first, webhooks and hybrid later, one processing path

Accepted 2026-11-25.

Ingestion and processing are separate. Polling, webhooks, schedules and manual runs only collect raw observations; normalization, deduplication, persistence, routing and execution are shared, and the workflow engine never knows the source.

Polling is the default and the only mode implemented: it needs outbound HTTPS only, works behind corporate firewalls and is the recommended on-premise mode. Detection latency equals the polling interval (default 300 s, administrator minimum via `BRIGHTFLOW_MIN_POLL_INTERVAL`, never below 30 s).

Connections store `event_mode`; only `polling` is accepted until the webhook gateway exists. Webhook mode will need a public HTTPS endpoint (customer DMZ or reverse proxy) served on a listener separate from the admin UI. Hybrid mode will combine webhooks for latency with polling for gap detection; both paths produce the same deduplication keys (ADR 0010) so the same change never runs a workflow twice. Changes that neither API can reconstruct — deletions, intermediate values between polls — are documented as limitations, not claimed.

Process roles: `serve` runs everything, `server` only HTTP, `worker` workflow jobs, `poller` polling jobs. All roles register every worker so the River leader can schedule periodic jobs; queues decide what a process executes.
