# 0022. Atlassian Cloud only: no new Jira Data Center connections

Accepted 2026-12-08.

BrightFlow is a hosted SaaS (ADR 0014, ADR 0015). ADR 0016 added Jira Data Center connections through an OAuth 2.0 incoming application link. The owner decided that BrightFlow connects to Atlassian Cloud only:

- A hosted service can reach Data Center only when the customer exposes Jira on public HTTPS port 443. Most Data Center sites sit behind a firewall, and asking customers to open them to a third party is the opposite of what they bought Data Center for.
- The Data Center path has never run against a live instance (docs/compliance/atlassian.md item 4b). Supporting it means a second REST version, search model and identity model to verify, document and support.
- Atlassian stopped selling new Data Center subscriptions on 2026-03-30 and ends Data Center on 2029-03-28, when licences become read-only ([Atlassian, 2025-09-08](https://www.atlassian.com/blog/announcements/atlassian-ascend), read 2026-12-08). New customers are on Cloud.
- The Atlassian work that is still open (items 4, 4a, 7, 12a, 13 and the Cloud app-level connection question) is about Cloud.

**Decision.** New Jira Data Center connections are refused with `data_center_not_available` (422), both on create and when an existing Jira Cloud connection would be changed into one. `GET /api/v1/connectors` leaves `oauth_authorization_code` out of the Jira authentication methods, and the web client offers the Data Center choice only when the server lists it. The new-workflow panel shows the Jira Data Center starting point only to workspaces that already have a Data Center connection.

The code stays. Connections created before this decision keep working: they can be listed, opened, renamed, authorized again, tested, used by workflows and deleted, and their run history is unchanged. No migration touches them. Gmail (also `oauth_authorization_code`) is not affected; the rule is limited to the `jira` connector.

**Reversal.** `BRIGHTFLOW_JIRA_DATA_CENTER=allow` lifts the refusal and lists the method again, which is how the integration test still exercises the Data Center flow. Removing the Data Center code (connectors/jira/datacenter.go, the callback path for Jira and the mock) is a separate decision once no workspace holds a Data Center connection.

**Not changed.** Confluence Cloud, Gmail and HTTP connections. The legal documents mention Jira Data Center; update them at their next revision.
