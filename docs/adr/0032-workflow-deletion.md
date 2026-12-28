# 0032. Only Administrators delete workflows with accountable runs

Accepted and implemented 2026-12-28.

## Context

Deleting a workflow deletes its runs and approvals, so they are missing from the approval and execution report (ADR 0031). Editors may delete workflows. An Editor could therefore remove the record of an approval or of a task on a machine agent.

## Decision

**Rule.** Only Administrators may delete a workflow with a run that reached an approval or an agent task. Others get `administrator_required_to_delete` and nothing changes; an active trigger stays active. Editors still delete workflows without such runs, and may deactivate any.

**Which runs count.** The version that ran decides, not the latest one, so removing the step first does not help. A run that has not ended counts if its version contains such a step, because it may still reach it.

**No gap.** The deletion locks the workflow's versions before it looks. A trigger that starts a run at that moment either commits first and is counted, or waits.

**Core.** Node types that are `Protected` or `Reservable` count. The workflow core does not know about approvals or agents. A type that is no longer registered counts as well.

**Audit.** `workflow.deleted` now holds the workflow's name in its detail, next to who deleted it and when.

## Limits

- Runs of a workflow that an Administrator deletes are still gone. Keeping them needs a decision on how long, together with the legal review.
- Workflows whose runs only had other action steps, such as Jira writes or HTTP requests, can still be deleted by Editors, although the report lists those steps.
- There is no page for the audit log; the entry is in the database.
- Deleting the whole workspace deletes everything, as before.

## Acceptance

TestWorkflowDeletion covers the roles, both kinds of step, an older version, a run that never reached the step, unfinished runs, ordinary actions, unknown step types, an active trigger after a refusal, a run that starts during the deletion and the audit entry. TestApprovals refuses the deletion while a run waits for an approval.
