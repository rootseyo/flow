# 0031. Approval and execution report

Accepted and implemented 2026-12-28.

## Context

IT and operations teams have to show an auditor who asked for a change, who approved it, what ran and how it ended. The Approvals page shows the 50 latest decisions, and execution details are one run at a time.

## Decision

**Content.** `GET /api/v1/reports/approvals?from&to&lang` returns a CSV file with one row per approval, agent task or other action step. It covers every run with such a step, not only runs with an approval, so that an agent task that ran without one is visible. A row has the run, workflow and version, who or what started it, the step, the agent and task, the approval's title and text as the approver saw them, the result, who decided and when, the comment, the error code and the agent's exit code. Inputs, outputs and the parameters of actions are left out, because they may hold data the auditor does not need.

**Period.** Whole days in the workspace's time zone, at most 366. A run belongs to the day it was created, so its steps stay together and each run is in exactly one period, even if the decision came later. Times carry their UTC offset.

**People.** Names or email addresses as they are today. A deleted account appears as "Deleted account" ("삭제된 계정"), because deletion anonymises the person (ADR 0019). Keeping names longer needs the legal review first.

**Access.** Administrators only, from the Approvals page. Each export is audited as `report.exported` with its period.

**File.** UTF-8 with a byte order mark, so that Excel reads Korean text. Text that a spreadsheet would run as a formula gets a leading apostrophe, because titles, comments and workflow names are written by others. Headers and labels are in English or Korean.

**Size.** Rows are read in batches of 1,000 from one database snapshot and streamed. If reading fails after the first bytes, the server breaks the connection, so a cut file is a failed download and not a short report.

## Limits

- **Deleted workflows are missing.** Deleting a workflow deletes its runs and approvals. Only Administrators may delete one whose runs reached an approval or agent task (ADR 0032), but Editors may still delete workflows with only other action steps, such as Jira writes. The audit log keeps the deletion with the workflow's name, and the decisions. The page says so. The report is therefore not proof of completeness against an Administrator.
- Commands that Administrators run from the Agents page are not included.
- The source of an event run is unknown once retention has removed the event (90 days by default).
- The file is not signed, so it can be changed after the download.
- An unfinished run changes when it is exported again later.

## Acceptance

TestReport covers rows, results, deleted accounts, other workspaces, days in the time zone, formulas, roles, the audit entry, batches and a failing writer. The approval browser test downloads the report of a decision made through the workflow engine.
