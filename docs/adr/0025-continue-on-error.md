# 0025. Per-step error policy and error branches

Accepted 2026-12-15.

Any failed step ended the whole execution. A flow that posts to a chat service and then updates Jira stopped at the chat failure, and nothing in the flow could react to it.

**Definition.** A step may set `onError` to `stop` (the default, also when the field is absent) or `continue`. Triggers cannot continue on error. An edge may use the new branch `when: "error"`, but only from a step that continues on error; validation rejects anything else. Existing definitions are unchanged.

**Execution.** Retries are unchanged: transient action errors are still retried and reconciled (ADR 0012), and the policy applies only to the step's final failure, including `action_outcome_uncertain`, expression and budget errors and failed agent steps. A step that continues on error is recorded with status `failed`, its error code and branch `error`. Its output becomes `{"error": code, "detail": earlier output}`; the detail (for example the end of an agent's output or an HTTP response) is dropped when it would exceed the output limits. Only the step's error edges are followed; its normal and condition edges are skipped, and the skip propagates as before. Later steps read the failure through `nodes.<step>.error`. The execution continues and can finish as `succeeded`. Checkpoint restore recognises such records by status and branch, so a resumed execution behaves the same.

**History and alerts.** The execution list's `failedNode` ignores handled failures; the step detail still shows the failed step and its code. Failure emails (ADR 0024) report only executions that end as `failed`, so a handled failure sends no email.

**Schema.** Migration 00026 allows `error` in `workflow_node_executions.branch`. Rolling it back turns handled failures into ordinary failed records first.

**Editor.** The step panel has "If this step fails: Stop the run / Continue the run". A step that continues shows an error handle at the bottom of its card and offers the error branch when connecting. Switching back to stop removes its error edges.

**Not done.** Configurable retry counts or delays per step; a per-execution "completed with errors" status; error branches from triggers.
