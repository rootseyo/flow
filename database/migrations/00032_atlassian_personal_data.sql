-- +goose Up
-- When a snapshot was read from Jira. Atlassian's personal data reporting API
-- needs the age of stored personal data (ADR 0033).
ALTER TABLE resource_snapshots ADD COLUMN retrieved_at timestamptz;
-- It was not recorded before. The issue's own update time is never later than
-- the read, so existing data is reported as older than it is, not newer.
UPDATE resource_snapshots SET retrieved_at = least(updated_at, now());
ALTER TABLE resource_snapshots ALTER COLUMN retrieved_at SET NOT NULL;
ALTER TABLE resource_snapshots ALTER COLUMN retrieved_at SET DEFAULT now();

-- Reporting state per Atlassian account. The account ID is stored only as a
-- SHA-256 hash, so a closed account can be recognised without keeping its ID.
CREATE TABLE atlassian_account_reports (
    account_hash bytea PRIMARY KEY CHECK (length(account_hash) = 32),
    -- active: nothing to do. updated: erase data read before reported_at.
    -- closed: erase everything and never report the account again.
    state text NOT NULL CHECK (state IN ('active', 'updated', 'closed')),
    reported_at timestamptz NOT NULL,
    next_report_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE atlassian_account_reports;
ALTER TABLE resource_snapshots DROP COLUMN retrieved_at;
