-- +goose Up
-- Retention and legal hold beyond people's own files (docs/plans/
-- organisations.md, O7 extended).
--
-- A legal hold on a space: an admin's, over every library of the space,
-- whatever its owners set. While it is on nothing in those libraries is
-- deleted for good (their trash, their files' versions) and neither the
-- space nor a library of it can be deleted. RESTRICT: the space (and a
-- team, whose space goes with it) cannot be deleted under it.
CREATE TABLE space_legal_holds (
    space_id bigint PRIMARY KEY REFERENCES spaces (id) ON DELETE RESTRICT,
    reason   text NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
    held_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    held_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX space_legal_holds_held_by ON space_legal_holds (held_by);

-- A person's hold reaches their Hearth Mail mailbox as a hold of Hearth
-- Mail's own (hearth-mail:LegalHold, scope the account): mail_hold is its id
-- there once placed ('' until then, or with no mailbox Hearth made).
-- Placing and releasing it are jobs (internal/mailprov holds.go), so a
-- hold never waits on the mail server.
ALTER TABLE legal_holds ADD COLUMN mail_hold text NOT NULL DEFAULT '' CHECK (length(mail_hold) <= 64);

-- +goose Down
ALTER TABLE legal_holds DROP COLUMN mail_hold;
DROP TABLE space_legal_holds;
