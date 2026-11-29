-- +goose Up
-- Accounts whose work is still referenced in a workspace they left (published
-- versions, executions, triggers) are anonymised instead of deleted: the row
-- stays for the references, the personal data is removed (ADR 0019).
ALTER TABLE users ADD COLUMN deleted_at timestamptz;

-- +goose Down
-- Anonymised rows stay; they are also disabled and have no password or identity.
ALTER TABLE users DROP COLUMN deleted_at;
