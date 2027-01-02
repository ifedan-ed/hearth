-- The content index's place in each mailbox (internal/index/mailsrc): the
-- change cursor and what the Mail settings show of its progress.

-- name: MailIndexAccount :one
SELECT * FROM mail_index_accounts WHERE account_id = $1;

-- name: MailIndexAccountsOfUser :many
SELECT * FROM mail_index_accounts WHERE user_id = $1 ORDER BY account_id;

-- name: MailIndexAccountIDs :many
SELECT account_id FROM mail_index_accounts ORDER BY account_id;

-- Start (or start over) an account: the identity it is indexed as and the
-- state read before listing it.
-- name: MailIndexStart :exec
INSERT INTO mail_index_accounts (account_id, user_id, jmap_account, username, email_state, state)
VALUES ($1, $2, $3, $4, $5, 'backfilling')
ON CONFLICT (account_id) DO UPDATE SET user_id = EXCLUDED.user_id, jmap_account = EXCLUDED.jmap_account,
    username = EXCLUDED.username, email_state = EXCLUDED.email_state, backfill_done = false, anchor = '',
    total = 0, state = 'backfilling', last_error = '';

-- name: MailIndexBackfillPage :exec
-- The total is the first page's: what arrives during the pass is added with
-- the changes after it.
UPDATE mail_index_accounts SET anchor = $2, total = CASE WHEN total = 0 THEN $3 ELSE total END, last_sync_at = now(), last_error = '' WHERE account_id = $1;

-- name: MailIndexBackfillDone :exec
UPDATE mail_index_accounts SET backfill_done = true, anchor = '' WHERE account_id = $1;

-- name: MailIndexSynced :exec
UPDATE mail_index_accounts SET email_state = $2, total = GREATEST(0, total + sqlc.arg(delta)::int),
    last_sync_at = now(), last_error = '' WHERE account_id = $1;

-- name: MailIndexSetState :exec
UPDATE mail_index_accounts SET state = $2 WHERE account_id = $1;

-- name: MailIndexSetError :exec
UPDATE mail_index_accounts SET state = 'error', last_error = $2 WHERE account_id = $1;

-- name: MailIndexDeleteAccount :exec
DELETE FROM mail_index_accounts WHERE account_id = $1;

-- name: MailIndexable :one
-- One mail account if its mail is indexed: its owner has not switched
-- mail search off (mail_prefs.semantic; no row is the default, on).
SELECT a.user_id, a.username FROM mail_accounts a LEFT JOIN mail_prefs p ON p.user_id = a.user_id
WHERE a.id = $1 AND coalesce(p.semantic, true);

-- name: MailIndexableOfUser :many
-- The person's own mailboxes that are indexed: the mail source's areas
-- and its check, one index read on every search.
SELECT a.id, a.username FROM mail_accounts a LEFT JOIN mail_prefs p ON p.user_id = a.user_id
WHERE a.user_id = $1 AND coalesce(p.semantic, true) ORDER BY a.id;
