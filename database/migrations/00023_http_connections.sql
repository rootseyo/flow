-- +goose Up
-- HTTP connections for the http.request node (ADR 0021): a base URL (site)
-- and a bearer token, Basic password or custom header value as the encrypted
-- credential. The Basic user name is stored in email, the header name in client_id.
ALTER TABLE connections DROP CONSTRAINT connections_auth_type_check;
ALTER TABLE connections ADD CONSTRAINT connections_auth_type_check CHECK (auth_type IN (
    'api_token', 'scoped_token', 'service_account', 'oauth_client_credentials', 'oauth_authorization_code',
    'http_bearer', 'http_basic', 'http_header'));
ALTER TABLE connections DROP CONSTRAINT connections_connector_check;
ALTER TABLE connections ADD CONSTRAINT connections_connector_check CHECK (connector IN ('jira', 'confluence', 'gmail', 'http'));

-- +goose Down
DELETE FROM connections WHERE connector = 'http';
ALTER TABLE connections DROP CONSTRAINT connections_connector_check;
ALTER TABLE connections ADD CONSTRAINT connections_connector_check CHECK (connector IN ('jira', 'confluence', 'gmail'));
ALTER TABLE connections DROP CONSTRAINT connections_auth_type_check;
ALTER TABLE connections ADD CONSTRAINT connections_auth_type_check CHECK (auth_type IN (
    'api_token', 'scoped_token', 'service_account', 'oauth_client_credentials', 'oauth_authorization_code'));
