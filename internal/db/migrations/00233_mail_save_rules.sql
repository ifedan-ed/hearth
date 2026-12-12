-- +goose Up
-- Saving attachments by rule (docs/mail-integration.md, section 5): "save
-- attachments from this sender to this folder", one rule per mailbox and
-- sender. The watcher queues a job for each new message from the sender
-- that has attachments (internal/mailapp saverules.go); the job copies them
-- from the mail server into the folder. Messages themselves are never
-- changed: phones and other mail programs keep plain attachments.
--
-- folder_id is the folder's entry (fs_entries.id), so a renamed or moved
-- folder keeps its rule; a folder the person can no longer reach (deleted,
-- unshared) stops the rule's saving with a notification, and the rule
-- stays until removed. No foreign key: entries in the trash keep their
-- ids, and reachability is the files service's to judge (PathOfID).
CREATE TABLE mail_save_rules (
    id         bigserial PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    account_id bigint NOT NULL REFERENCES mail_accounts (id) ON DELETE CASCADE,
    -- The sender's address, lowercased.
    sender     text NOT NULL CHECK (sender = lower(sender) AND length(sender) BETWEEN 3 AND 254),
    folder_id  bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, sender)
);
-- The settings list is per person.
CREATE INDEX mail_save_rules_user ON mail_save_rules (user_id);

-- +goose Down
DROP TABLE mail_save_rules;
