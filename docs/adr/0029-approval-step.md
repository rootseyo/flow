# 0029. Human approval step in workflows

Accepted and implemented 2026-12-26.

## Context

The first customers are IT and operations teams of companies with 50–500 people that use Jira. The first product for them is one flow: a Jira request, a person's approval, a task on an in-house server, and a record of who approved what. Triggers, Jira actions and agent steps exist. A step that waits for a person does not: the passkey approval of agents (ADR 0023) signs a fixed command when a workflow is published, not each run.

What the code allowed and prevented before this decision:

- `ActionPending` already parks a step by snoozing its River job, and a snooze does not use up a River attempt. `agent.run` waits this way, checking every five seconds.
- Action steps cannot choose a branch. Only conditions and handled errors set one, and the database, the JSON Schema and the editor each list the allowed names.
- An edge without `when` is followed after any successful result. After an approval step it would run on rejection too.
- `ActionCall.Attempt` counts visits, not errors. After five visits, `classify` turns any unclassified error, such as a short database failure while checking, into a final `action_outcome_uncertain`. A step that waits for days would reach that count and then fail on the first such error. Agent steps that ran longer than about 20 seconds had this problem.
- `requested_by` is the person who activated the trigger for event, schedule and webhook runs. It is not the person who made the request in Jira.
- An execution unfinished for an hour is reported as stalled.

## Decision

**Step.** `core.approval` is a new node type registered by `internal/integrations`; `internal/approvals` stores requests and decisions. The workflow core imports neither.

| Field | Meaning |
| --- | --- |
| `title`, `message` | Templates with `{{ expression }}`, evaluated once and stored, so a retry cannot change what the approver saw |
| `approvers`, `members` | `administrators`, or `members` with 1–20 named members of any role; the first decision counts |
| `timeoutHours` | 1–720, default 72 |
| `allowRequester` | Default false: whoever started a manual run cannot decide it |

**Outcome.** The step has the branches `approved` and `rejected`, and every edge leaving it must name a branch (or `error`); publishing fails otherwise. The output is `{decision, decidedBy, decidedAt, comment}`, where `decidedBy` is the member's ID. No decision in time fails the step with `approval_expired`, and no eligible approver fails it with `approval_no_approver`; both follow the step's error policy (ADR 0025). A title over 200 or a message over 10,000 characters fails with `approval_text_too_long` rather than being cut, because a shortened request could hide what is approved. Silence never counts as approval.

**Core changes.** An action may return a result with a branch, which must be one its type declares. Visits that only wait are recorded in `workflow_action_attempts.waits` and no longer count towards `MaxActionAttempts`, and each of them clears the errors before it, so only consecutive errors end a step that waits for weeks. This also fixes the agent step problem above.

**Waiting.** Migration 00030 adds `workflow_approvals`, unique per execution and step, with the rendered text, approvers, deadline and decision, and allows the two new branch names. The job snoozes until the deadline, but at most one minute at a time. The decision is stored and the job woken with River's `JobRetryTx` in one transaction. A job that is running at that moment is not woken by River, so the one-minute limit is the fallback. An expired request and a decision compete for the same row, so exactly one wins.

**Deciding.** `GET /api/v1/approvals` lists the workspace's open requests, marking those the caller can decide, and the 50 latest decisions; `POST /api/v1/approvals/{id}/decision` decides one. Everyone in the workspace sees requests, as they see executions. The server checks membership, the approver list and the requester rule when the decision is made, locks the row, and answers 409 if it is already decided or expired. Rejection requires a comment. The decision and its audit entry are written together.

**Finding requests.** An Approvals page that works at phone width shows the workflow, title, message, who or what started the run and the deadline. When the installation can send email, one job per approver emails a link to that page. The email has the title and the deadline but not the message. The email has no approve button, because mail scanners open links.

**Changing a protected flow.** While the latest version contains an approval step, only Administrators may publish the next version, or run or activate an older one, or replace the webhook URL of an active older one (checked under a lock on the workflow, so a version published at the same moment counts); others get `administrator_required_for_approval`. The rule covers every change, not only the approval step itself, because reordering steps, adding a path around the approval or rewording the request also changes what is approved. Editors save a draft and an Administrator publishes it. Editors may still create such a flow, add an approval to one without it, and run or activate its latest version. The node type sets `Protected`; the workflow core does not know about approvals.

**State.** The execution stays `running`. The API adds `waitingFor: "approval"`, the UI shows "Waiting for approval", and the stalled check ignores executions with an open approval. Approvals are deleted with their execution or workspace.

## Limits

- **An Editor can build a separate workflow without an approval.** The rule above protects a flow that has the step; it does not stop an Editor from creating another flow that runs the same named agent task or Jira write, or from deleting the flow. Fixed shell commands are safe from this, because only Administrators may publish them. A workspace can reserve agent tasks to Administrators (ADR 0030); this is off by default and does not cover Jira writes or other connectors, so do not sell the step as a complete control against editors.
- **Publishing does not move an active trigger.** If an older version without the approval is already active, it keeps running until someone activates the new version.
- **The master enforces the approval, not the agent.** The agent still runs only commands or tasks its host allows, but a compromised master could skip the approval. Do not describe the step as cryptographically enforced.
- **The Jira reporter is not checked against the approver.** Jira may hide email addresses, so the page shows the reporter only if the message includes it.
- Steps run one at a time, so an approval on one branch also holds steps on parallel branches that come later in the order.

## Not in the first version

Several required approvers, approval in order, delegation, reminders, a passkey for each decision, Slack or KakaoTalk notifications, and deciding from Jira.

## Open question

The audit report should name the approver, but account deletion anonymises the person (ADR 0019). The first version stores the member ID and shows "deleted account" afterwards. Keeping the name longer needs the legal review.

## Acceptance

Integration tests must show:

1. Approve and reject each follow only their own branch.
2. Expiry fails the step, and `continue` takes the error branch.
3. Two simultaneous decisions store one.
4. A non-approver, another workspace, a removed member and the requester are refused.
5. A worker restart while waiting keeps the request, and the next step runs once.
6. A decision made while the job is running is still picked up.
7. More than five waiting visits followed by a temporary error do not fail the step, for approvals and for agent steps.
8. Migration 00030 rolls back and re-applies.

9. An Editor cannot publish over a version with an approval, nor an Editor or Operator run or activate an older one; an Administrator can, and a refused publish keeps the draft.

A browser test in Chrome covers building the flow and deciding at phone width.
