# 0011. Atlassian API compliance as a release gate

Accepted 2026-11-25.

BrightFlow uses only public Jira Cloud REST APIs and documented authentication, does not circumvent rate limits, requests minimal fields, and does not copy Atlassian code or UI. Product features follow verified Atlassian policy rather than assumptions drawn from other vendors' integrations.

Each authentication method carries a support level exposed by the API and UI: `supported`, `pending_verification`, `internal_use_only` or `planned`. Nothing below `supported` is marketed as approved. The live checklist is docs/compliance/atlassian.md; unresolved items (service-account 2LO in distributed products, trademark use, Developer Terms, Marketplace listing) block a customer release until resolved, in writing where Atlassian's confirmation is needed. Forge apps and Marketplace listing are out of scope for the MVP.
