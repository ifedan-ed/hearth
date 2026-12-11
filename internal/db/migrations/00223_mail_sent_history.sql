-- +goose Up
-- Other contacts from mail sent before Hearth watched the mailbox
-- (internal/mailapp senthistory.go): where the one-time reading of a
-- mailbox's Sent folder stands. Expand only: a new table, which the
-- previous release never reads or writes.
--
-- A row per mailbox once its reading began; no row means not begun. The
-- reading goes newest first, a page a time, and the row is what lets it
-- go on where it stopped after a deploy. Removing the mailbox removes
-- the row with it.
CREATE TABLE mail_sent_history (
    -- The primary key is also the foreign key's index.
    account_id bigint PRIMARY KEY REFERENCES mail_accounts (id) ON DELETE CASCADE,
    -- The mail server's id of the last sent message read ('' before the
    -- first page): the next page starts right after it.
    anchor     text NOT NULL DEFAULT '',
    -- Sent messages read so far.
    messages   integer NOT NULL DEFAULT 0,
    -- Set when the whole folder was read; the reading never runs again.
    done_at    timestamptz
);

-- +goose Down
DROP TABLE mail_sent_history;
