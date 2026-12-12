-- +goose Up
-- SAML 2.0 connections: an sso_connections row of type 'saml' holds the IdP metadata (uploaded, or
-- fetched from saml_metadata_url and refreshed daily); issuer is the IdP's entityID, client_id stays empty. The SP
-- key pair signs AuthnRequests only when saml_sign_requests is on. saml_assertions is the replay table: every
-- accepted assertion ID is kept until it could no longer be accepted anyway.

ALTER TABLE sso_connections
    DROP CONSTRAINT sso_connections_client_id_check,
    ADD CONSTRAINT sso_connections_client_id_check CHECK (type = 'saml' OR client_id <> ''),
    ADD COLUMN saml_metadata_url    text NOT NULL DEFAULT '',  -- '' = uploaded XML
    ADD COLUMN saml_metadata        text NOT NULL DEFAULT '',  -- IdP metadata XML
    ADD COLUMN saml_metadata_at     timestamptz,               -- last fetch or upload
    ADD COLUMN saml_email_attribute text NOT NULL DEFAULT '',  -- '' = the usual email attribute names
    ADD COLUMN saml_sign_requests   boolean NOT NULL DEFAULT false,
    ADD COLUMN saml_sp_key_enc      bytea,                     -- SP signing key (PKCS#8), AES-256-GCM envelope
    ADD COLUMN saml_sp_cert         bytea,                     -- its self-signed certificate (DER)
    ADD CONSTRAINT sso_connections_saml_check CHECK (type <> 'saml' OR saml_metadata <> '');

CREATE TABLE saml_assertions (
    connection_id bigint NOT NULL REFERENCES sso_connections ON DELETE CASCADE,
    assertion_id  text   NOT NULL,
    expires_at    timestamptz NOT NULL,
    PRIMARY KEY (connection_id, assertion_id)
);
CREATE INDEX saml_assertions_expires_idx ON saml_assertions (expires_at);

-- +goose Down
DROP TABLE saml_assertions;
DELETE FROM sso_connections WHERE type = 'saml';
ALTER TABLE sso_connections
    DROP CONSTRAINT sso_connections_saml_check,
    DROP COLUMN saml_metadata_url, DROP COLUMN saml_metadata, DROP COLUMN saml_metadata_at,
    DROP COLUMN saml_email_attribute, DROP COLUMN saml_sign_requests, DROP COLUMN saml_sp_key_enc, DROP COLUMN saml_sp_cert,
    DROP CONSTRAINT sso_connections_client_id_check,
    ADD CONSTRAINT sso_connections_client_id_check CHECK (client_id <> '');
