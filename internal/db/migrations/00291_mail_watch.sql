-- +goose Up
-- Where Hearth's watcher of a mailbox stands (internal/mailapp watch.go),
-- so mail that arrives while no Hearth instance watches is still acted on
-- when one does again: its invitations go to Calendar, a save rule saves
-- its attachments, and the last day's mail is announced. Expand only: a
-- new table, which the previous release never reads or writes.
--
-- A row per mailbox once it was looked at; no row means never watched, and
-- the watcher starts from the mailbox as it is.
CREATE TABLE mail_watch (
    -- The primary key is also the foreign key's index.
    account_id  bigint PRIMARY KEY REFERENCES mail_accounts (id) ON DELETE CASCADE,
    -- The mail server's state (JMAP Email/changes) up to which every
    -- change was handled.
    email_state text NOT NULL,
    -- The newest Inbox message handled: when it was received, as the mail
    -- server wrote it, and its id ('': none yet). Read when the server
    -- cannot say what changed since email_state, as for every IMAP mailbox
    -- after a restart, whose states live in the process.
    newest_at   text NOT NULL,
    newest_id   text NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE mail_watch;
