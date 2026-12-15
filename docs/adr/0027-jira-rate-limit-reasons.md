# 0027. Jira rate-limit reasons and quota warnings

Accepted 2026-12-15. Refines the rate-limit handling of ADR 0005 and docs/compliance/atlassian.md item 6.

Source: [Jira Cloud rate limiting](https://developer.atlassian.com/cloud/jira/platform/rate-limiting/) (last updated 2026-12-14; points-based quota enforcement since 2026-03-02). Until now every 429 paused the whole connection for `Retry-After`, or one minute without it, and no other header was read.

**What Atlassian documents.** A 429 carries `Retry-After` (seconds), `X-RateLimit-Reset` (ISO 8601) and `RateLimit-Reason`: `jira-quota-global-based` and `jira-quota-tenant-based` (hourly points quotas: "Pause all API requests until the window resets"), `jira-burst-based` (per endpoint and method: "Requests to other endpoints are unaffected") and `jira-per-issue-on-write` (writes to one issue: "you can continue making other API requests normally"). `X-RateLimit-NearLimit: true` means less than 20% of the quota remains. Quotas reset at the top of each UTC hour, with no gradual throttling.

**Decision.**
- The Jira client reads `RateLimit-Reason` and `X-RateLimit-Reset` from 429 responses only. A reason that is not one of the four documented values is dropped. `Retry-After` remains the minimum wait; when it is absent, the wait is until `X-RateLimit-Reset`; when both are absent, one minute as before.
- Quota reasons, and a 429 without a known reason, pause every request of the connection (polling, actions, tests) as before, and the reason is stored (`connections.rate_limit_reason`, migration 00028). Burst and per-issue limits no longer pause the connection: the polling stream backs off with its own jittered backoff (at least `Retry-After`), and an action retries after `Retry-After`.
- A request that was already in flight when the pause began can no longer lift it: recording an outcome keeps an active pause and the RATE_LIMITED status.
- `X-RateLimit-NearLimit: true` on any response of a polling run is recorded (`connections.near_limit_at`), and the stream's next poll waits twice its interval (at most the maximum backoff), so the remaining requests are spread over the hour instead of exhausting the quota. The next run without the warning returns to the normal interval.
- The connection shows the pause end and its reason, and a warning when the quota was nearly used within the last hour; System health warns with `connections_near_limit`.

**Not done.** The near-limit signal is collected only by polling runs, not by actions or connection tests; `RateLimit`/`RateLimit-Policy` and the beta headers are not read; there is no circuit breaker for repeated 5xx beyond the polling stream's backoff. Rate limits were not tested against a real Atlassian site, as the page asks ("Do not perform rate limit testing against Atlassian cloud tenants"); tests use a fake Jira.
