-- +goose Up
-- Agents enrolled with an install code authenticate with an Ed25519 key they
-- generated on their host: the registration keeps the public key, and digest
-- becomes its SHA-256 key ID. Each signed request carries a nonce, kept until
-- its timestamp can no longer be accepted, so captured requests cannot be
-- replayed.
ALTER TABLE agent_registrations
    ADD COLUMN public_key bytea CHECK (length(public_key) = 32);
CREATE TABLE agent_nonces (
    digest bytea NOT NULL,
    nonce bytea NOT NULL CHECK (length(nonce) = 16),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (digest, nonce)
);
CREATE INDEX agent_nonces_expiry ON agent_nonces (expires_at);

-- Passkeys administrators sign remote commands with. Agents pin the public
-- keys at installation; this list is what the Agents page puts in install
-- commands.
CREATE TABLE agent_signers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id uuid REFERENCES users(id) ON DELETE SET NULL,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    credential_id bytea NOT NULL CHECK (length(credential_id) BETWEEN 1 AND 1023),
    public_key bytea NOT NULL CHECK (length(public_key) <= 1024),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, credential_id)
);

-- The administrator's signed approval of a command, checked by the agent.
ALTER TABLE agent_jobs ADD COLUMN approval jsonb;

-- +goose Down
ALTER TABLE agent_jobs DROP COLUMN approval;
DROP TABLE agent_signers, agent_nonces;
DELETE FROM agent_registrations WHERE public_key IS NOT NULL;
ALTER TABLE agent_registrations DROP COLUMN public_key;
