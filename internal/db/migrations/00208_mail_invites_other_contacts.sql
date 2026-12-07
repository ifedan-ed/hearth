-- +goose Up
-- Two mail settings and one table (docs/mail-integration.md, sections 3
-- and 4; internal/mailapp arrivals.go and others.go). Expand only: a new
-- table and two columns with defaults, which the previous release never
-- reads or writes.

-- "Other contacts": people a person wrote to who are in neither their
-- contacts nor the directory, read from the To, Cc and Bcc of the mail
-- that reaches their Sent folder (Hearth's watcher of each mailbox).
-- They are offered as recipients after the directory and the person's
-- contacts, and count as known senders to the spam filter.
--
-- A table of its own, not an address book in internal/pim: the entries
-- are an address and the name the mail gave it, carry a use count a
-- vCard has no place for, and are never synced to phones over CardDAV
-- as a book. "Add to contacts" makes a real card and removes the row.
CREATE TABLE mail_other_contacts (
    user_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Folded as the mail channel compares addresses (pim.FoldAddress).
    email     text NOT NULL CHECK (email = lower(email) AND length(email) BETWEEN 3 AND 254),
    -- The name the latest mail gave the address ('' when none).
    name      text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
    -- How many sent messages had this recipient (since it was kept).
    uses      integer NOT NULL DEFAULT 1 CHECK (uses > 0),
    last_used timestamptz NOT NULL DEFAULT now(),
    -- The primary key is also the index every lookup uses: one person's
    -- rows (a range of the index), and an address among them.
    PRIMARY KEY (user_id, email)
);

-- Per person: whether Other contacts are kept (on unless switched off;
-- switching off deletes them, mailapp.SetOtherContacts).
ALTER TABLE mail_prefs ADD COLUMN other_contacts boolean NOT NULL DEFAULT true;

-- Per person: which invitations that arrive by mail are put in Hearth
-- Calendar unanswered (Google's "Add invitations to my calendar"):
-- 'known' from people they know (the default, Maintainer 2026-11-26),
-- 'always', or 'never'. Checked in Go (mailapp.SetInvitations), so no
-- CHECK is added to an existing table.
ALTER TABLE mail_prefs ADD COLUMN invitations text NOT NULL DEFAULT 'known';

-- +goose Down
ALTER TABLE mail_prefs DROP COLUMN invitations;
ALTER TABLE mail_prefs DROP COLUMN other_contacts;
DROP TABLE mail_other_contacts;
