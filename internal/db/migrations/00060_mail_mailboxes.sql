-- +goose Up
-- Several mailboxes side by side (docs/design.md, "Mail: mailboxes"):
--
-- colour: each mailbox's mark in the sidebar, the combined inbox's rows
-- and the reader, one of a fixed set of names the web app turns into its
-- light and dark shades. A new mailbox takes the first name its owner's
-- other mailboxes do not use (internal/mailapp colours.go); existing ones
-- get them here in their order.
--
-- native: the person's own address on Hearth Mail. At most one per
-- person; it is listed first, is the default sender of new mail, and only
-- an admin removes it (`hearth mail native`). Every other mailbox is an
-- additional one the person added.
ALTER TABLE mail_accounts
    ADD COLUMN colour text NOT NULL DEFAULT 'blue'
        CHECK (colour IN ('blue', 'orange', 'violet', 'green', 'pink', 'teal', 'amber', 'slate')),
    ADD COLUMN native boolean NOT NULL DEFAULT false;

UPDATE mail_accounts a SET colour = (ARRAY['blue', 'orange', 'violet', 'green', 'pink', 'teal', 'amber', 'slate'])[1 + (o.n - 1) % 8]
FROM (SELECT id, row_number() OVER (PARTITION BY user_id ORDER BY position, id) AS n FROM mail_accounts) o
WHERE o.id = a.id;

CREATE UNIQUE INDEX mail_accounts_native ON mail_accounts (user_id) WHERE native;

-- +goose Down
DROP INDEX mail_accounts_native;
ALTER TABLE mail_accounts DROP COLUMN native, DROP COLUMN colour;
