-- +goose Up
-- Retention and legal hold (docs/plans/organisations.md, O7). keep_days:
-- the deleted files and the old versions of the people a policy covers
-- are kept at least this long (0: as Hearth keeps them, TRASH_DAYS and
-- the versions' thinning); the longest of the policies covering someone
-- wins. A legal hold on a person: nothing of theirs is deleted for good
-- (their trash, their files' versions, their account) until an admin
-- releases it.
ALTER TABLE security_policies
    ADD COLUMN keep_days integer NOT NULL DEFAULT 0 CHECK (keep_days BETWEEN 0 AND 36500);

CREATE TABLE legal_holds (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE RESTRICT,
    reason     text NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
    held_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    held_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX legal_holds_held_by ON legal_holds (held_by);

-- +goose Down
DROP TABLE legal_holds;
ALTER TABLE security_policies DROP COLUMN keep_days;
