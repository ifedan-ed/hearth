-- +goose Up
-- Search by meaning for mail (internal/mailindex): how far each mail
-- account is indexed, and which of its emails have vectors in Qdrant. No
-- mail content is kept here, only ids and progress. Account ids are mail
-- accounts' ids (migration 00013) kept as plain numbers: an account is
-- forgotten here by the index itself, after its vectors are deleted, so a
-- cascade from the account table would leave vectors without a record.
CREATE TABLE mail_index_accounts (
    account_id    bigint PRIMARY KEY,
    user_id       bigint NOT NULL,
    -- The JMAP account and sign-in that were indexed: when either changes
    -- the account now names another mailbox and is indexed from scratch.
    jmap_account  text NOT NULL DEFAULT '',
    username      text NOT NULL DEFAULT '',
    -- The Email state changes are read from; empty before the first pass.
    email_state   text NOT NULL DEFAULT '',
    backfill_done boolean NOT NULL DEFAULT false,
    -- The last email id of the backfill (newest first), to resume after.
    anchor        text NOT NULL DEFAULT '',
    -- Emails in the account at the last count.
    total         integer NOT NULL DEFAULT 0,
    state         text NOT NULL DEFAULT 'idle' CHECK (state IN ('idle', 'backfilling', 'syncing', 'error')),
    last_error    text NOT NULL DEFAULT '',
    last_sync_at  timestamptz
);
CREATE INDEX mail_index_accounts_user ON mail_index_accounts (user_id);

CREATE TABLE mail_index_emails (
    account_id bigint NOT NULL REFERENCES mail_index_accounts (account_id) ON DELETE CASCADE,
    email_id   text NOT NULL,
    PRIMARY KEY (account_id, email_id)
);

-- +goose Down
DROP TABLE mail_index_emails;
DROP TABLE mail_index_accounts;
