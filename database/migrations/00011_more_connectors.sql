-- +goose Up
-- Confluence Cloud and Gmail connections, and OAuth 2.0 authorization code
-- connections (Jira Data Center incoming links, Google). ADR 0016.
ALTER TABLE connections DROP CONSTRAINT connections_auth_type_check;
ALTER TABLE connections ADD CONSTRAINT connections_auth_type_check CHECK (auth_type IN (
    'api_token', 'scoped_token', 'service_account', 'oauth_client_credentials', 'oauth_authorization_code'));
ALTER TABLE connections DROP CONSTRAINT connections_connector_check;
ALTER TABLE connections ADD CONSTRAINT connections_connector_check CHECK (connector IN ('jira', 'confluence', 'gmail'));

-- A pending authorization: the browser that started it holds the binding
-- cookie, and the provider returns the state. Both are stored as hashes.
CREATE TABLE connection_authorizations (
    state_hash bytea PRIMARY KEY,
    binding_hash bytea NOT NULL,
    connection_id uuid NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    verifier text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX connection_authorizations_expiry ON connection_authorizations (expires_at);

-- +goose Down
DROP TABLE connection_authorizations;
DELETE FROM connections WHERE connector <> 'jira' OR auth_type = 'oauth_authorization_code';
ALTER TABLE connections DROP CONSTRAINT connections_connector_check;
ALTER TABLE connections ADD CONSTRAINT connections_connector_check CHECK (connector IN ('jira'));
ALTER TABLE connections DROP CONSTRAINT connections_auth_type_check;
ALTER TABLE connections ADD CONSTRAINT connections_auth_type_check CHECK (auth_type IN (
    'api_token', 'scoped_token', 'service_account', 'oauth_client_credentials'));
