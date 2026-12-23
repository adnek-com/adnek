-- +goose Up
-- Tamper-evident audit log (IAM-7): every audit event is a link of a hash chain, one chain per organization and one
-- for instance-level events (org_id NULL, chain 0). seq counts the chain's events from 1, prev_hash is the hash of
-- the event before it (32 zero bytes for seq 1), hash = SHA-256(prev_hash || canonical fields, adnek_audit_hash).
-- A BEFORE INSERT trigger fills the three columns under a row lock on the chain's head (audit_chain_heads), so
-- concurrent writers, old pods during the rollout and SQL inserts are chained alike; a caller's values are ignored.
--
-- Genesis: rows written before this migration are not sealed afterwards (seq, prev_hash and hash stay NULL; the
-- verifier skips them). Sealing them now would prove nothing about their past. Each chain starts at its first event
-- after the upgrade; audit_chain_heads.started_at records when.
--
-- The chain survives the two sanctioned changes: the IP truncation after 30 days (the hash covers the IP's /24 or
-- /48 network only) and the retention purge, which records per chain, in the transaction that removes them, how
-- many chained events it removed (purged) and the highest seq among them (purged_seq). The verifier accepts missing
-- events only up to purged_seq and only as many as were purged. Request work (adnek_app) may read the heads but not
-- change them.
ALTER TABLE audit_events ADD COLUMN seq bigint, ADD COLUMN prev_hash bytea, ADD COLUMN hash bytea;
-- The verifier reads one chain in seq order.
CREATE INDEX audit_events_chain_idx ON audit_events (org_id, seq) WHERE seq IS NOT NULL;

CREATE TABLE audit_chain_heads (
    org_id        integer PRIMARY KEY, -- 0 = instance-level events
    seq           bigint NOT NULL DEFAULT 0,
    hash          bytea NOT NULL DEFAULT decode(repeat('00', 32), 'hex'),
    started_at    timestamptz NOT NULL DEFAULT now(),
    purged_seq    bigint NOT NULL DEFAULT 0, -- the highest seq the retention purge removed
    purged        bigint NOT NULL DEFAULT 0  -- chained events the retention purge removed
);
ALTER TABLE audit_chain_heads ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON audit_chain_heads USING (adnek_tenant_ok(org_id));
-- Request work (adnek_app) may read the heads but not write them (the guard of 00132; roles.sql re-grants DML).
CREATE TRIGGER audit_chain_heads_guard BEFORE INSERT OR UPDATE OR DELETE ON audit_chain_heads
    FOR EACH ROW EXECUTE FUNCTION adnek_audit_append_only();

-- The canonical form: a JSON array of the fields in a fixed order (jsonb text output is deterministic), the time in
-- UTC with microseconds, the IP as its /24 or /48 network.
-- +goose StatementBegin
CREATE FUNCTION adnek_audit_hash(prev bytea, seq bigint, id bigint, occurred_at timestamptz, org_id integer,
    actor_type text, actor_id bigint, actor_label text, credential_type text, credential_id bigint,
    oauth_client_id text, action text, target_type text, target_id text, site_id integer, outcome text, ip inet,
    user_agent text, request_id text, details jsonb) RETURNS bytea LANGUAGE sql STABLE PARALLEL SAFE AS $$
    SELECT sha256(prev || convert_to(jsonb_build_array(seq, id,
        to_char(occurred_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'), org_id, actor_type, actor_id,
        actor_label, credential_type, credential_id, oauth_client_id, action, target_type, target_id, site_id, outcome,
        network(set_masklen(ip, CASE WHEN family(ip) = 4 THEN 24 ELSE 48 END))::text, user_agent, request_id,
        details)::text, 'UTF8'))
$$;
-- +goose StatementEnd

-- Sees every chain head for its own statements ('*', as the pre-org functions of 00044), whatever the caller's
-- scope: an org request also writes instance-level events.
-- +goose StatementBegin
CREATE FUNCTION adnek_audit_chain() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    prev text := COALESCE(current_setting('adnek.org_id', true), '');
    k integer := COALESCE(NEW.org_id, 0);
    s bigint;
    h bytea;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    SELECT seq, hash INTO s, h FROM audit_chain_heads WHERE org_id = k FOR UPDATE;
    IF NOT FOUND THEN
        INSERT INTO audit_chain_heads (org_id) VALUES (k) ON CONFLICT DO NOTHING;
        SELECT seq, hash INTO s, h FROM audit_chain_heads WHERE org_id = k FOR UPDATE;
    END IF;
    NEW.seq := s + 1;
    NEW.prev_hash := h;
    NEW.hash := adnek_audit_hash(h, NEW.seq, NEW.id, NEW.occurred_at, NEW.org_id, NEW.actor_type, NEW.actor_id,
        NEW.actor_label, NEW.credential_type, NEW.credential_id, NEW.oauth_client_id, NEW.action, NEW.target_type,
        NEW.target_id, NEW.site_id, NEW.outcome, NEW.ip, NEW.user_agent, NEW.request_id, NEW.details);
    UPDATE audit_chain_heads SET seq = NEW.seq, hash = NEW.hash WHERE org_id = k;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER audit_chain BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION adnek_audit_chain();

-- Definer rights, pinned search_path, owned by adnek_system when it exists (as in 00047, 00119).
-- +goose StatementBegin
DO $$
DECLARE
    sys boolean := COALESCE((SELECT pg_has_role(current_user, oid, 'MEMBER') FROM pg_roles WHERE rolname = 'adnek_system'), false);
BEGIN
    EXECUTE format('ALTER FUNCTION adnek_audit_chain() SECURITY DEFINER SET search_path = %I, pg_temp', current_schema());
    IF sys THEN
        EXECUTE format('GRANT CREATE ON SCHEMA %I TO adnek_system', current_schema());
        ALTER FUNCTION adnek_audit_chain() OWNER TO adnek_system;
        EXECUTE format('REVOKE CREATE ON SCHEMA %I FROM adnek_system', current_schema());
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER audit_chain ON audit_events;
DROP FUNCTION adnek_audit_chain();
DROP FUNCTION adnek_audit_hash(bytea, bigint, bigint, timestamptz, integer, text, bigint, text, text, bigint, text, text,
    text, text, integer, text, inet, text, text, jsonb);
DROP TABLE audit_chain_heads; -- with its guard trigger
ALTER TABLE audit_events DROP COLUMN hash, DROP COLUMN prev_hash, DROP COLUMN seq;
