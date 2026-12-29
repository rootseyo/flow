-- Atlassian personal data reporting (ADR 0033).

-- name: AccountReports :many
SELECT * FROM atlassian_account_reports WHERE account_hash = ANY(sqlc.arg(hashes)::bytea[]);

-- name: SaveAccountReports :exec
INSERT INTO atlassian_account_reports (account_hash, state, reported_at, next_report_at)
SELECT unnest(sqlc.arg(hashes)::bytea[]), unnest(sqlc.arg(states)::text[]), sqlc.arg(reported_at)::timestamptz, sqlc.arg(next_report_at)::timestamptz
ON CONFLICT (account_hash) DO UPDATE SET
    state = EXCLUDED.state, reported_at = EXCLUDED.reported_at, next_report_at = EXCLUDED.next_report_at
WHERE atlassian_account_reports.state <> 'closed';

-- name: ForgetAccountReports :exec
-- Accounts that were not due again are no longer in the stored data. Closed
-- accounts stay so that they are erased without another report.
DELETE FROM atlassian_account_reports WHERE state <> 'closed' AND next_report_at < now() - interval '30 days';

-- name: ReportingConnections :many
-- Jira Cloud connections authorized through BrightFlow's Atlassian app. Any of
-- them can report for the whole app; the configured one comes first.
SELECT c.id FROM connections c JOIN credentials s ON s.connection_id = c.id
WHERE c.connector = 'jira' AND c.auth_type = 'oauth_authorization_code' AND c.client_id = ''
ORDER BY (c.id::text = sqlc.arg(preferred)::text) DESC, (c.status = 'CONNECTED') DESC, c.created_at, c.id LIMIT 5;
