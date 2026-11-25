# 0012. Side-effecting action nodes with recorded attempts and reconciliation

Accepted 2026-11-25.

Connector action nodes (`jira.updateIssue`, `jira.transitionIssue`, `jira.addComment`) are registered through `internal/integrations`; the workflow core only knows the `ActionHandler` contract (`Perform`, `Reconcile`). Configuration fields other than the connection are CEL expressions, evaluated once per execution.

**Execution.** A pure node runs inside the execution's row-locked transaction. An action node runs in three steps:

1. Transaction: evaluate the expressions and insert `workflow_action_attempts` (execution, position, idempotency key `bf:{execution}:{node}`, request). Later visits reuse the stored request, so a retry sends exactly what the first attempt intended. Each visit increments `attempts`.
2. No transaction: call the external system.
3. Transaction: re-lock, check the checkpoint has not moved, store the node result and advance.

**Retries never repeat a write blindly.** From the second attempt on, `Reconcile` runs first and returns the earlier result when the write already took effect: comments are tagged with the key in an entity property (`brightflow.action`) and found again; transitions are applied when the issue already has the target status; field updates set values and are safe to resend. Outcomes: permanent errors (validation, 4xx, unavailable transition) fail the node; uncertain writes (no response, 5xx after sending) and transient errors return an error so River retries; 429 and the connection's rate-limit pause snooze the job for `Retry-After`. After `MaxActionAttempts` (5) the node fails with `action_outcome_uncertain` for a person to inspect. A crash between steps 2 and 3 is handled like an uncertain write.

Issue creation is not offered yet: Jira cannot search issue properties set through REST without an app-indexed property, so an uncertain create cannot be reconciled reliably.

**Loop prevention.** After each write the handler reads the issue's new `updated` timestamp and records it in `connector_writes`. When polling observes that exact version, the event is stored with `origin = brightflow`, and subscriptions do not receive it unless the trigger sets `includeSelfChanges`. A change made by a person between BrightFlow's write and its read-back would be misattributed; the window is one request. Independently, a workflow is not started for the same resource more than `LoopLimit` (20) times within `LoopWindow` (10 minutes); further deliveries are recorded as `loop_limit`. Suppressed deliveries are rows in `event_deliveries` without an execution, visible in event history.

Duplicate protection is therefore layered: event deduplication (ADR 0010), one delivery per event and workflow, and one effect per action attempt.
