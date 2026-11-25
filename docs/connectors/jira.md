# Jira Cloud

## Authentication

| Method | Support | Input | Requests |
| --- | --- | --- | --- |
| Service account OAuth 2.0 (client credentials) | Pending Atlassian confirmation for distributed use | Cloud ID, client ID, client secret | Token from `https://auth.atlassian.com/oauth/token`; API at `https://api.atlassian.com/ex/jira/<cloudId>/rest/api/3` with Bearer |
| Account API token | Internal use only | Site URL, email, token | `https://<site>.atlassian.net/rest/api/3` with Basic |
| Scoped account token | Internal use only | Cloud ID, email, scoped token | API gateway with Basic |
| Service account API token | Internal use only | Cloud ID, token | API gateway with Bearer |

Atlassian does not allow third-party products to collect API tokens, so the token methods are only for testing and your organization's own integrations. See docs/compliance/atlassian.md.

To create an OAuth credential, an organization admin opens Atlassian Administration → Directory → Service accounts, creates or selects a service account, grants it access to the Jira site, and creates an **OAuth 2.0 credential** with the Jira scopes the workflows need (polling needs read access to issues and search). The client secret is shown once. Find the cloud ID at `https://<site>.atlassian.net/_edge/tenant_info`. See [Atlassian's guide](https://support.atlassian.com/user-management/docs/create-oauth-2-0-credential-for-service-accounts/).

BrightFlow requests access tokens itself, uses the lifetime in each token response, renews before expiry, and lets only one process request a token for a connection at a time. Secrets and tokens are encrypted and are never returned by the API.

## Enable connection storage

Generate a 32-byte random key using openssl rand -base64 32 and store the result in a protected secret file outside the repository. For a native BrightFlow process, set BRIGHTFLOW_CREDENTIAL_KEY_FILE to that file. The BRIGHTFLOW_CREDENTIAL_KEY environment variable is another supported source. Restore the same key with database backups. The runtime accepts one v1 key and supports replacing individual secrets via connection edit.

For Compose, supply the protected host path as BRIGHTFLOW_CREDENTIAL_KEY_PATH and use the optional secret overlay. The BrightFlow container runs as uid 65532 and needs read access to the mounted file.

```sh
docker compose -f docker-compose.yml -f deployments/docker/compose.jira.yml up -d --build
```

In BrightFlow, open **Jira connections**, save a connection, then select **Test connection**. The test reads the current account, records the connection status, and stores the account's time zone, which the poller needs to build JQL date windows.

## Polling triggers

A workflow whose trigger is **Jira polling trigger** (`jira.trigger`) runs for changes in a JQL scope without any inbound network access.

| Setting | Meaning |
| --- | --- |
| Connection | The Jira connection to poll |
| Events | `jira.issue.created`, `jira.issue.updated`, `jira.issue.transitioned` |
| JQL filter | Scope such as `project = DEV`; no ORDER BY |
| Only when these fields change | Optional field IDs (e.g. `priority`, `customfield_10020`) for updated/transitioned events |
| Polling interval | Seconds, default 300, minimum set by the administrator |
| Initial sync | Start from now (default) or process changes since a date within 30 days, which requires confirmation |

Use **Test JQL** to preview the approximate match count. Publish, then **Activate** the version. Workflows on the same connection and JQL share one polling stream. Manage streams under **Event sources**: poll now, enable or disable, reset the checkpoint (administrators, with confirmation), recent runs, event history and API usage.

Detection limits: each poll compares the issue with its previous snapshot, so several changes to one field between polls appear as one change from the first to the last value. Deleted issues and comments are not detected. Changes become visible after Jira's search index catches up; a two-minute overlap window covers typical delays.

## Action steps

| Step | Settings (CEL expressions) | Retry behaviour |
| --- | --- | --- |
| Update Jira issue | issue, fields (map of field ID to value; not status) | Same values are sent again |
| Transition Jira issue | issue, target status (name or ID), optional fields | Treated as done when the issue already has the status |
| Add Jira comment | issue, text | The comment carries an idempotency key property; a retry looks for it before commenting |

`issue` defaults to `input.resourceKey`, the issue that triggered the run. Outputs (`nodes.<id>`) include `issue`, `issueId`, `status`, `reconciled` and, for comments, `commentId`. If Jira does not confirm a write, BrightFlow checks the issue before trying again and stops after five attempts with `action_outcome_uncertain`.

Changes made by these steps are recognised when they are polled back and do not start workflows unless the trigger enables **Include changes made by BrightFlow**. A workflow runs at most 20 times per issue in 10 minutes. Creating issues is not available yet.

## Jira operations

Authenticate to BrightFlow and POST JSON to `/api/v1/connections/{id}/jira`. Only workspace administrators can use this endpoint. Send one of the following action objects.

| Action | Additional fields | Jira behavior |
| --- | --- | --- |
| get | issue | Gets an issue by key or ID |
| edit-fields | issue | Gets editable fields and allowed values |
| search | jql, optional nextPageToken | Uses enhanced JQL search and returns a page with up to 25 issues |
| create | fields | Creates an issue with Jira field IDs and their native values |
| update | issue, fields | Edits issue fields such as customfield_10022 |
| transitions | issue | Lists available transitions with required fields |
| transition | issue, targetStatus and/or transitionId, optional fields | Resolves status by ID or name and applies the selected transition |
| comment | issue, text | Adds plain text as an Atlassian Document Format comment |
| update-comment | issue, commentId, text | Updates a comment using Atlassian Document Format |

Use Atlassian Document Format objects in fields such as description. An ambiguous transition returns 422 and requires a transition ID. Jira validates field values, permissions and workflow constraints. BrightFlow forwards Retry-After on rate limits. If it returns jira_write_uncertain, inspect the issue in Jira before submitting another write. See [issues and transitions](https://developer.atlassian.com/cloud/jira/platform/rest/v3/api-group-issues/), [enhanced JQL](https://developer.atlassian.com/cloud/jira/platform/rest/v3/api-group-issue-search/) and [ADF](https://developer.atlassian.com/cloud/jira/platform/apis/document/structure/).

Fetch metadata from `GET /api/v1/connections/{id}/metadata/{resource}`. Resources are projects, fields, priorities, statuses, issue-types, users, components and versions. Supply key for the project ID on issue-types, the project key or ID on components and versions, or the search term on users. Supply startAt for paginated Jira resources. The first page of unfiltered resources is cached for five minutes. Use `POST /api/v1/connections/{id}/refresh?resource=projects` to refresh a resource explicitly.

The application tests use a local HTTPS mock. Jira Cloud verification requires a separately approved test site and account.
