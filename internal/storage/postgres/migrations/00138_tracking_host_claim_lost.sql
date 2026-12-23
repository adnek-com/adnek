-- +goose Up
-- Tracking host claims (00137), two follow-ups:
-- 1. A verified claim that goes away (an operator frees the host: docs/tracking/multi-domain.md#verify-the-tracking-domain,
--    or verified_at is cleared) un-verifies the org's sites with that host, so they are no longer served. A deleted claim
--    is re-created as pending with a new token while a site of the org still uses the host: the old TXT record no longer
--    verifies it. Skipped when the org itself is being deleted (the cascade removes its sites and claims).
-- 2. The site trigger reads the claim with FOR SHARE: a site saved while VerifyTrackingHost runs waits for it and sees
--    the verified claim (RecordHostProof then flags the sites in a second statement, which sees a site saved first).
-- +goose StatementBegin
CREATE FUNCTION adnek_tracking_host_claim_lost() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM orgs WHERE id = OLD.org_id) THEN
        RETURN NULL;
    END IF;
    UPDATE sites SET tracking_host_verified = false
    WHERE org_id = OLD.org_id AND tracking_host = OLD.host AND tracking_host_verified;
    IF TG_OP = 'DELETE' AND EXISTS (SELECT 1 FROM sites WHERE org_id = OLD.org_id AND tracking_host = OLD.host) THEN
        INSERT INTO tracking_host_claims (org_id, host, token)
        VALUES (OLD.org_id, OLD.host, replace(gen_random_uuid()::text, '-', ''))
        ON CONFLICT (org_id, host) DO NOTHING;
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER tracking_host_claims_deleted AFTER DELETE ON tracking_host_claims
    FOR EACH ROW EXECUTE FUNCTION adnek_tracking_host_claim_lost();
CREATE TRIGGER tracking_host_claims_unverified AFTER UPDATE OF verified_at ON tracking_host_claims
    FOR EACH ROW WHEN (OLD.verified_at IS NOT NULL AND NEW.verified_at IS NULL)
    EXECUTE FUNCTION adnek_tracking_host_claim_lost();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION adnek_tracking_host_claim() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.tracking_host IS NULL THEN
        NEW.tracking_host_verified := false;
    ELSIF TG_OP = 'INSERT' OR NEW.tracking_host IS DISTINCT FROM OLD.tracking_host THEN
        INSERT INTO tracking_host_claims (org_id, host, token)
        VALUES (NEW.org_id, NEW.tracking_host, replace(gen_random_uuid()::text, '-', ''))
        ON CONFLICT (org_id, host) DO NOTHING;
        SELECT verified_at IS NOT NULL INTO NEW.tracking_host_verified FROM tracking_host_claims
        WHERE org_id = NEW.org_id AND host = NEW.tracking_host FOR SHARE;
        NEW.tracking_host_verified := coalesce(NEW.tracking_host_verified, false);
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER tracking_host_claims_unverified ON tracking_host_claims;
DROP TRIGGER tracking_host_claims_deleted ON tracking_host_claims;
DROP FUNCTION adnek_tracking_host_claim_lost();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION adnek_tracking_host_claim() RETURNS trigger LANGUAGE plpgsql AS $$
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
