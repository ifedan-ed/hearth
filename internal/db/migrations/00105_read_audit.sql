-- +goose Up
-- The audit of reads (docs/plans/organisations.md, O6): who opened or
-- downloaded which file, which message they opened through Hearth, which
-- contact or event they looked at. Off by default (it is personal data
-- about staff): on for the people a security policy with audit_reads
-- covers. Written in batches by internal/readaudit, never a statement per
-- read on a request's path.
ALTER TABLE security_policies ADD COLUMN audit_reads boolean NOT NULL DEFAULT false;

-- One read. The person is kept by id and name, so an entry outlives the
-- account; the thing by its kind, its id there and its name when read.
CREATE TABLE audit_reads (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at          timestamptz NOT NULL,
    user_id     bigint NOT NULL,
    username    text NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('file', 'mail', 'contact', 'event')),
    target      text NOT NULL,
    target_name text NOT NULL DEFAULT '',
    action      text NOT NULL CHECK (action IN ('opened', 'downloaded')),
    ip          text NOT NULL DEFAULT ''
);
CREATE INDEX audit_reads_at ON audit_reads (at DESC);
CREATE INDEX audit_reads_user ON audit_reads (user_id, at DESC);

-- How long audit entries (the log and the reads) are kept: 0 for always.
-- A timed job deletes what is older, and records that it did.
CREATE TABLE audit_settings (
    id        boolean PRIMARY KEY DEFAULT true CHECK (id),
    keep_days integer NOT NULL DEFAULT 0 CHECK (keep_days BETWEEN 0 AND 36500)
);

-- +goose Down
DROP TABLE audit_settings, audit_reads;
ALTER TABLE security_policies DROP COLUMN audit_reads;
