-- +goose Up
-- Mail joins the content index (docs/plans/one-index.md, step a).
--
-- Mail is indexed for everyone unless they switch it off (Maintainer,
-- 2026-11-28: "like Copilot does"), as files are: the switch's default
-- becomes on. Rows written before were all off, by the old default and
-- not by anyone's choice the table could tell apart (nobody had switched
-- it on), so they follow the new default.
ALTER TABLE mail_prefs ALTER COLUMN semantic SET DEFAULT true;
UPDATE mail_prefs SET semantic = true WHERE NOT semantic;

-- Which messages are indexed is index_docs now (scope 'mail:<account>');
-- mail_index_accounts stays as the change cursor per mailbox.
DROP TABLE mail_index_emails;

-- +goose Down
CREATE TABLE mail_index_emails (
    account_id bigint NOT NULL REFERENCES mail_index_accounts (account_id) ON DELETE CASCADE,
    email_id   text NOT NULL,
    PRIMARY KEY (account_id, email_id)
);
ALTER TABLE mail_prefs ALTER COLUMN semantic SET DEFAULT false;
