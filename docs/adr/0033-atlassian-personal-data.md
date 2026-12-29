# 0033. Report and erase Atlassian personal data

Accepted, implemented and deployed 2026-12-29.

## Context

BrightFlow stores names, email addresses and account IDs of Jira users: in events, issue snapshots, run inputs and step results. Atlassian requires apps that store personal data to report the accounts periodically and to erase or refresh the data on request ([User privacy guide for app developers](https://developer.atlassian.com/cloud/jira/software/user-privacy-developer-guide/), read 2026-12-29). The developer console asks 3LO apps to confirm that they implemented this.

## Decision

**Request.** `POST https://api.atlassian.com/app/report-accounts/` with up to 90 accounts, each with the time its oldest stored piece was read. `closed` and `updated` are the possible requests; 204 means nothing to do.

**What is stored is what is reported.** A pass scans the stored data instead of keeping a register while writing. A register can miss a writer or outlive deleted data; a scan cannot. Only data that came from Atlassian counts: Jira events, snapshots, inputs of runs started with a Jira event, and Jira search results. An `accountId` in a webhook or HTTP response may belong to another system and is never sent to Atlassian. `unknown` and the editor's example event are skipped.

**Schedule.** A River job every 173 minutes, counted from the start of the process, so it does not run at a fixed time of day. Each account is sent once per cycle: 7 days, or what the `Cycle-Period` header says. The state is saved after every request, so an interrupted pass sends only the rest. One job exists at a time; after a 429 it waits for `Retry-After`.

**State.** `atlassian_account_reports` holds a SHA-256 hash of the account ID, never the ID. A closed account stays there: Atlassian watches for apps that keep asking about closed accounts, and Jira may return such an account in an issue again. It is then erased without a report.

**Erasure.** Both requests erase; polling reads current data again when an issue changes. For `updated`, only data read before the report goes. In a finished run, the input, step results, action requests, approval texts and AI prompts are erased together, including the name inside other text. Values become empty strings so that expressions still find the field. A snapshot loses the whole field, which the poller treats as unknown: an erasure is not a change of the issue and starts no workflow.

**Token.** Any Jira Cloud connection authorized through BrightFlow's app. Atlassian recommends the app owner's account; `BRIGHTFLOW_ATLASSIAN_REPORT_CONNECTION` selects that connection. If its grant no longer works, another one is used. Reporting failures do not change a connection's status.

**Search results.** `jira.searchIssues` now returns `assigneeAccountId` next to `assignee`. Without it a stored name could not be traced to its account.

## Limits

- The unit of `Cycle-Period` is not documented. 1 to 90 is read as days, 3600 and more as seconds, anything else as 7 days with a warning in the log.
- A run that has not finished keeps its values until it ends, for example while it waits for an approval.
- A one-word name in Latin letters ("Support") is removed only where it is the whole value, not inside a text.
- Text without an account next to it cannot be found: search results stored before this change, comments and pages already written to Jira or Confluence, sent email, output of agents, and account IDs that users typed into workflow definitions.
- If a field changes in Jira right after its snapshot was erased, that one change is not listed in the event.
- Backups hold erased data until they are pruned. After a restore, accounts closed since the backup are reported once more and erased again.
- A pass reads all stored Jira events. That is fine at today's size; with millions of events it needs an index of accounts.
- Without a 3LO connection nothing can be reported; the log says so.
- Atlassian accepted the first live report on 2026-12-29 (one account, no erasure requested), with the scopes the app already has. An erasure request, a refusal and a different `Cycle-Period` have been tested against a mock only.

## Acceptance

TestPersonalDataReporting (PostgreSQL and a mock of Atlassian), internal/privacy tests, TestSearchKeepsAssigneeAccount.
