-- +goose Up
-- Tracking host ownership (GAP-1, docs/tracking/multi-domain.md#verify-the-tracking-domain): a tracking host is no longer
-- first-come across orgs. Each org that sets a host gets a claim with a random token; the host stays pending (not
-- served, not in the snippet) until the DNS TXT record _adnek-challenge.<host> = adnek-verification=<token> is found.
-- The first org that verifies owns the host (unique index on verified claims); a pending claim blocks nobody, so the
-- old exclusion constraint goes. Hosts saved before this migration are grandfathered as verified.
CREATE TABLE tracking_host_claims (
    org_id      integer NOT NULL REFERENCES orgs ON DELETE CASCADE,
    host        text NOT NULL CHECK (host <> '' AND host = lower(host)),
    token       text NOT NULL CHECK (length(token) BETWEEN 16 AND 64),
    created_at  timestamptz NOT NULL DEFAULT now(),
    checked_at  timestamptz,
    verified_at timestamptz,
    PRIMARY KEY (org_id, host)
);
CREATE UNIQUE INDEX tracking_host_claims_verified_key ON tracking_host_claims (host) WHERE verified_at IS NOT NULL;

ALTER TABLE sites DROP CONSTRAINT sites_tracking_host_org_excl,
    ADD COLUMN tracking_host_verified boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT sites_tracking_host_verified_check CHECK (NOT tracking_host_verified OR tracking_host IS NOT NULL);

-- Grandfathering (migrations see every org): the exclusion constraint kept each host in one org, so the unique index holds.
INSERT INTO tracking_host_claims (org_id, host, token, verified_at, checked_at)
SELECT DISTINCT org_id, tracking_host, replace(gen_random_uuid()::text, '-', ''), now(), now()
FROM sites WHERE tracking_host IS NOT NULL;
UPDATE sites SET tracking_host_verified = true WHERE tracking_host IS NOT NULL;

ALTER TABLE tracking_host_claims ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON tracking_host_claims USING (adnek_tenant_ok(org_id));

-- Every write path of sites.tracking_host (REST, MCP, bootstrap, restore) goes through these triggers: a new host gets
-- a pending claim of the site's org (kept if the org already has one) and the site's verified flag follows the claim;
-- a claim no site of its org uses any more (trashed sites count) is dropped, verified or not. They run with the
-- caller's scope, which is the site's org (or every org for system work).
-- +goose StatementBegin
CREATE FUNCTION adnek_tracking_host_claim() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.tracking_host IS NULL THEN
        NEW.tracking_host_verified := false;
    ELSIF TG_OP = 'INSERT' OR NEW.tracking_host IS DISTINCT FROM OLD.tracking_host THEN
        INSERT INTO tracking_host_claims (org_id, host, token)
        VALUES (NEW.org_id, NEW.tracking_host, replace(gen_random_uuid()::text, '-', ''))
        ON CONFLICT (org_id, host) DO NOTHING;
        NEW.tracking_host_verified := EXISTS (SELECT 1 FROM tracking_host_claims
            WHERE org_id = NEW.org_id AND host = NEW.tracking_host AND verified_at IS NOT NULL);
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER sites_tracking_host_claim BEFORE INSERT OR UPDATE OF tracking_host ON sites
    FOR EACH ROW EXECUTE FUNCTION adnek_tracking_host_claim();

-- +goose StatementBegin
CREATE FUNCTION adnek_tracking_host_unclaim() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.tracking_host IS NOT NULL AND (TG_OP = 'DELETE' OR NEW.tracking_host IS DISTINCT FROM OLD.tracking_host) THEN
        DELETE FROM tracking_host_claims c WHERE c.org_id = OLD.org_id AND c.host = OLD.tracking_host
            AND NOT EXISTS (SELECT 1 FROM sites s WHERE s.org_id = OLD.org_id AND s.tracking_host = OLD.tracking_host);
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER sites_tracking_host_unclaim AFTER UPDATE OF tracking_host OR DELETE ON sites
    FOR EACH ROW EXECUTE FUNCTION adnek_tracking_host_unclaim();

-- +goose Down
DROP TRIGGER sites_tracking_host_unclaim ON sites;
DROP TRIGGER sites_tracking_host_claim ON sites;
DROP FUNCTION adnek_tracking_host_unclaim();
DROP FUNCTION adnek_tracking_host_claim();
-- The exclusion constraint needs one org per host again: pending hosts are removed.
UPDATE sites SET tracking_host = NULL, tracking_host_strict = false WHERE tracking_host IS NOT NULL AND NOT tracking_host_verified;
ALTER TABLE sites DROP CONSTRAINT sites_tracking_host_verified_check, DROP COLUMN tracking_host_verified,
    ADD CONSTRAINT sites_tracking_host_org_excl EXCLUDE USING gist (tracking_host WITH =, org_id WITH <>);
DROP TABLE tracking_host_claims;
