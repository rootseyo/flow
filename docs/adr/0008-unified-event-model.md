# 0008. Unified event envelope

Accepted 2026-11-25.

Every connector emits `connector.Event` (schemaVersion "1.0"): id, workspaceId, connectionId, connector, source (`webhook|polling|schedule|manual|internal`), type (`jira.issue.created|updated|transitioned`), resourceId/resourceKey, occurredAt, receivedAt, deduplicationKey, correlationId, payload and changes. Changes carry fieldId, from, to and, when available, changelog id, author and time.

Events are stored in `normalized_events` and the envelope is the workflow input, so expressions use `input.type`, `input.resourceKey`, `input.payload.fields…` and `input.changes`. If the envelope exceeds execution input limits (64 KiB, depth and value counts), the payload is reduced to snapshot values, then to identifiers, and marked `payloadTruncated`.

Field values in changes and snapshots are reduced to identifying parts (id, key, name, value, displayName, accountId); Atlassian Document Format is reduced to text plus a SHA-256. This keeps snapshots small and comparisons stable against volatile metadata such as avatar URLs. Comparisons are made on canonical JSON, never on stored bytes, because PostgreSQL `jsonb` changes key order and whitespace.
