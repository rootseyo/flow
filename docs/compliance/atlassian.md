# Atlassian compliance checklist

Status of the requirements in the integration strategy. "Verified" means checked against an Atlassian source on the date shown; it is not legal advice. Re-verify every item before a release and before any customer installation.

| # | Requirement | Status | Evidence / next step |
| --- | --- | --- | --- |
| 1 | Use only public, documented REST APIs | Done | Enhanced search `POST /rest/api/3/search/jql`, `POST /rest/api/3/search/approximate-count`, `GET /myself`, issue, transition, comment and metadata endpoints. No deprecated `/search`. |
| 2 | Official authentication only | Done | Service account OAuth 2.0 client credentials per [Atlassian](https://support.atlassian.com/user-management/docs/create-oauth-2-0-credential-for-service-accounts/) (verified 2026-11-25). |
| 3 | Do not collect API tokens in a distributed product | Enforced in product messaging | Atlassian prohibits third-party apps from collecting user **and** service-account API tokens ([guidance](https://www.atlassian.com/blog/development/building-secure-and-scalable-integrations-our-guidance-for-third-party-apps), enforcement from 2026-01-01). Token types remain for internal testing and are labelled "internal use only" in UI, API (`support: internal_use_only`) and docs. Decide before release whether to remove them from customer builds. Hosted operation refuses them (`auth_method_not_available`, ADR 0014). |
| 4 | Customer-managed service account client credentials in a vendor-distributed self-hosted product, and in the hosted service at app.brightnetworks.kr (ADR 0014) | **REQUIRES_VERIFICATION** | Not addressed by Atlassian's published guidance. The hosted service stores customers' client secrets on BrightNetworks infrastructure, so include it in the written question. Ask Atlassian (developer support / partner manager) in writing. Until answered: label as pending verification, do not market as approved. |
| 5 | Do not ask customers to create their own 3LO app per tenant | Done | Not implemented. 3LO stays Planned until a vendor-owned distributable app and broker design are approved (ADR 0006). |
| 6 | Respect rate limits | Done (core) | `Retry-After` honoured as a minimum; all polling for the connection pauses until it passes; exponential backoff with jitter; per-stream leases; shared streams. Points-based quotas and `RateLimit-*` headers are not yet parsed — Open. |
| 7 | Least-privilege scopes | Partial | Polling needs `read:jira-work` (classic) or the granular issue/search read scopes; preview additionally uses approximate count. Document exact granular scopes after testing with an approved tenant — Open. |
| 8 | No technical-limit circumvention | Done | One credential per connection; no token rotation across accounts to evade limits (strategy §22). |
| 9 | Customer data protection | Done | Secrets and access tokens AES-256-GCM encrypted and bound to workspace and connection; never logged or returned; snapshots keep reduced field values only. |
| 10 | Trademark use | Open | Review "Jira", "Atlassian" usage in UI, website and docs against the Atlassian trademark guidelines. |
| 11 | Developer Terms, Customer Agreement, Marketplace third-party integration guidelines | Open | Legal review. No Marketplace listing or partnership is claimed. |
| 12 | Webhooks | Not started | Registration rules differ by auth type; verify before Phase 6. |
| 12a | Write actions | Done | Issue edit, transitions and comments use public endpoints. Comments carry a `brightflow.action` entity property holding the idempotency key; verify that entity properties on comments are allowed for the scopes in use with an approved tenant. Required scopes: `write:jira-work` (classic) or the granular issue/comment write scopes — Open. |
| 13 | Live tenant verification | Open | All tests use a mock Jira. Run the suite against an approved test tenant before beta. |
