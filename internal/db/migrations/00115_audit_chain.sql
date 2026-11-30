-- +goose Up
-- Tamper evidence for the audit log (docs/plans/organisations.md, O6;
-- decisions.md, "The audit log's hash chain"). Every entry is sealed once,
-- in the order the sealer finds it committed: chain_seq is its place in
-- the chain, prev_hash the hash of the entry before it (32 zero bytes for
-- the first), hash the SHA-256 of prev_hash and the entry's fields
-- (internal/audit chain.go, canon). An entry changed, removed or put back
-- in another place breaks every hash after it.
--
-- Entries are written without a seal, in the transaction of their change,
-- so a sign-in or an admin action never waits on a chain lock; the sealer
-- (job audit.seal, and before every verify and export) chains whatever is
-- committed.
ALTER TABLE audit_log ADD COLUMN chain_seq bigint UNIQUE,
    ADD COLUMN prev_hash bytea,
    ADD COLUMN hash bytea;
-- What the sealer reads next: only entries not yet sealed, by id.
CREATE INDEX audit_log_unsealed ON audit_log (id) WHERE chain_seq IS NULL;

-- The log stays append-only, with two narrow exceptions, both checked here
-- rather than trusted to the code: an entry may be sealed once (its three
-- chain columns set from nothing, every other field unchanged), and a
-- sealed entry may be deleted by the retention prune, which says so in its
-- own transaction (hearth.audit_prune) and deletes only up to a day's
-- anchor, so the chain left still starts from a known hash.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit_log_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.chain_seq IS NULL AND NEW.chain_seq IS NOT NULL
       AND NEW.prev_hash IS NOT NULL AND NEW.hash IS NOT NULL
       AND (NEW.id, NEW.at, NEW.actor_id, NEW.actor_name, NEW.action, NEW.target_type, NEW.target_id,
            NEW.target_name, NEW.ip, NEW.user_agent, NEW.details)
           IS NOT DISTINCT FROM
           (OLD.id, OLD.at, OLD.actor_id, OLD.actor_name, OLD.action, OLD.target_type, OLD.target_id,
            OLD.target_name, OLD.ip, OLD.user_agent, OLD.details) THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'DELETE' AND OLD.chain_seq IS NOT NULL
       AND current_setting('hearth.audit_prune', true) = 'on' THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'audit_log is append-only';
END $$;
-- +goose StatementEnd

-- A day's anchor: the chain's head (its place and hash) when the sealer
-- first ran after that day ended (UTC). Anchors are never deleted, so a
-- pruned log still verifies from the last anchor before its first entry;
-- the backup copies them into the keys repository, outside this database,
-- and each is logged as it is made.
CREATE TABLE audit_anchors (
    day  date PRIMARY KEY,
    seq  bigint NOT NULL,
    hash bytea NOT NULL,
    at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_anchors_seq ON audit_anchors (seq);

-- +goose StatementBegin
CREATE FUNCTION audit_anchors_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_anchors is append-only';
END $$;
-- +goose StatementEnd
CREATE TRIGGER audit_anchors_no_change BEFORE UPDATE OR DELETE ON audit_anchors
    FOR EACH ROW EXECUTE FUNCTION audit_anchors_append_only();
CREATE TRIGGER audit_anchors_no_truncate BEFORE TRUNCATE ON audit_anchors
    FOR EACH STATEMENT EXECUTE FUNCTION audit_anchors_append_only();

-- +goose Down
DROP TABLE audit_anchors;
DROP FUNCTION audit_anchors_append_only;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit_log_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append-only';
END $$;
-- +goose StatementEnd
DROP INDEX audit_log_unsealed;
ALTER TABLE audit_log DROP COLUMN hash, DROP COLUMN prev_hash, DROP COLUMN chain_seq;
