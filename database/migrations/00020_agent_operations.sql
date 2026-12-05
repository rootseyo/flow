-- +goose Up
-- One-time enrollment codes: a registration may wait for its first install,
-- holding only the hash of a short-lived code, and a registered agent may get
-- a replacement code without losing its name, labels or run history.
ALTER TABLE agent_registrations
    ALTER COLUMN digest DROP NOT NULL,
    ADD COLUMN enrollment_digest bytea UNIQUE CHECK (length(enrollment_digest) = 32),
    ADD COLUMN enrollment_expires_at timestamptz,
    -- Labels group agents, so a workflow step can run on any matching agent.
    ADD COLUMN labels text[] NOT NULL DEFAULT '{}' CHECK (cardinality(labels) <= 16),
    ADD COLUMN created_at timestamptz NOT NULL DEFAULT now(),
    ADD CONSTRAINT agent_registrations_credential CHECK (digest IS NOT NULL OR enrollment_digest IS NOT NULL),
    ADD CONSTRAINT agent_registrations_enrollment CHECK ((enrollment_digest IS NULL) = (enrollment_expires_at IS NULL));
CREATE INDEX agent_registrations_labels ON agent_registrations USING gin (labels);

-- A job may target a label until an agent with that label claims it. Running
-- jobs can be cancelled, and report their output while they run.
ALTER TABLE agent_jobs
    ALTER COLUMN agent DROP NOT NULL,
    ADD COLUMN label text CHECK (label ~ '^[a-z][a-z0-9-]{0,62}$'),
    ADD COLUMN cancel_requested_at timestamptz,
    DROP CONSTRAINT agent_jobs_result_check,
    ADD CONSTRAINT agent_jobs_result_check CHECK (result BETWEEN -4 AND 255),
    ADD CONSTRAINT agent_jobs_target CHECK (agent IS NOT NULL OR (label IS NOT NULL AND lease IS NULL));
CREATE INDEX agent_jobs_label_pending ON agent_jobs (workspace_id, label, requested_at)
    WHERE agent IS NULL AND lease IS NULL;

-- +goose Down
DROP INDEX agent_jobs_label_pending;
DELETE FROM agent_jobs WHERE agent IS NULL;
UPDATE agent_jobs SET result = -3 WHERE result = -4;
ALTER TABLE agent_jobs
    DROP CONSTRAINT agent_jobs_target,
    DROP CONSTRAINT agent_jobs_result_check,
    ADD CONSTRAINT agent_jobs_result_check CHECK (result BETWEEN -3 AND 255),
    DROP COLUMN cancel_requested_at,
    DROP COLUMN label,
    ALTER COLUMN agent SET NOT NULL;
DROP INDEX agent_registrations_labels;
DELETE FROM agent_registrations WHERE digest IS NULL;
ALTER TABLE agent_registrations
    DROP CONSTRAINT agent_registrations_enrollment,
    DROP CONSTRAINT agent_registrations_credential,
    DROP COLUMN created_at,
    DROP COLUMN labels,
    DROP COLUMN enrollment_expires_at,
    DROP COLUMN enrollment_digest,
    ALTER COLUMN digest SET NOT NULL;
