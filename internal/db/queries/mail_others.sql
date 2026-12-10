-- "Other contacts": people a person wrote to who are in neither their
-- contacts nor the directory (internal/mailapp others.go; migration
-- 208). Every statement reads one person's rows through the primary key
-- (user_id, email).

-- The person's switch, locked for the rest of the transaction: recording
-- sent mail and switching off then run one after the other, so nothing
-- recorded can outlive the switch-off. The row is made first (with the
-- table's defaults) when the person never set a mail setting.
-- name: EnsureMailPrefs :exec
INSERT INTO mail_prefs (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING;

-- name: LockOtherContactsSwitch :one
SELECT other_contacts FROM mail_prefs WHERE user_id = $1 FOR SHARE;

-- name: SetMailOtherContacts :exec
INSERT INTO mail_prefs (user_id, other_contacts) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET other_contacts = EXCLUDED.other_contacts, updated_at = now();

-- Recipients of one sent message (folded, each once, names in the same
-- order, '' for none): new ones are added, the others counted once more
-- and given the latest name the mail had for them.
-- name: AddOtherContacts :exec
INSERT INTO mail_other_contacts (user_id, email, name)
SELECT @user_id::bigint, e.email, left(coalesce((@names::text[])[e.i], ''), 200)
FROM unnest(@emails::text[]) WITH ORDINALITY AS e(email, i)
ON CONFLICT (user_id, email) DO UPDATE
SET uses = least(mail_other_contacts.uses, 2147483646) + 1, last_used = now(),
    name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE mail_other_contacts.name END;

-- Mail arrived from people already kept (they answered): they move up
-- among the suggestions, without counting as written to.
-- name: TouchOtherContacts :exec
UPDATE mail_other_contacts SET last_used = now()
WHERE user_id = @user_id AND email = ANY(@emails::text[]);

-- name: DropOtherContacts :execrows
DELETE FROM mail_other_contacts WHERE user_id = @user_id AND email = ANY(@emails::text[]);

-- name: ClearOtherContacts :exec
DELETE FROM mail_other_contacts WHERE user_id = $1;

-- Which of these addresses (folded) are among the person's Other
-- contacts: the spam filter's "known sender".
-- name: OtherContactsWithAddresses :many
SELECT email FROM mail_other_contacts WHERE user_id = @user_id AND email = ANY(@emails::text[]);

-- Other contacts holding the words typed (lower case) in the address or
-- the name: an address or a name starting with them, or a word of either
-- starting with them, first; then the most written to, the latest, the
-- address. One person's rows are read (a range of the primary key),
-- which stays within the autocomplete's budget at thousands of rows
-- (docs/performance.md, "Other contacts").
-- name: OtherContactsMatching :many
SELECT email, name, uses FROM mail_other_contacts
WHERE user_id = @user_id AND (strpos(email, @query::text) > 0 OR strpos(lower(name), @query::text) > 0)
ORDER BY (starts_with(email, @query::text) OR starts_with(lower(name), @query::text)
          OR strpos(translate(email, '.-_+@', '     '), ' ' || @query::text) > 0
          OR strpos(lower(name), ' ' || @query::text) > 0) DESC,
         uses DESC, last_used DESC, email
LIMIT @lim;

-- The person's Other contacts for the Contacts screen, the most written
-- to first.
-- name: OtherContacts :many
SELECT email, name, uses, last_used FROM mail_other_contacts WHERE user_id = @user_id
ORDER BY uses DESC, last_used DESC, email
LIMIT @lim;

-- The person's own addresses as Hearth knows them: their account's and
-- every mailbox they connected or own. Mail to these is mail to oneself
-- and never kept.
-- name: OwnMailAddresses :many
SELECT lower(u.email)::text AS address FROM users u WHERE u.id = @user_id AND u.email IS NOT NULL
UNION
SELECT lower(m.username)::text FROM mail_accounts m WHERE m.user_id = @user_id
UNION
SELECT p.address::text FROM mail_provisioned p WHERE p.user_id = @user_id AND p.delete_at IS NULL;

-- People found in mail sent before Hearth watched the mailbox
-- (senthistory.go): each with the name that mail gave them and when the
-- latest message to them was sent. Someone kept already is not counted
-- again: only a later date moves them up, and a missing name is filled.
-- Running it twice with the same rows changes nothing.
-- name: AddOtherContactsFromHistory :exec
INSERT INTO mail_other_contacts (user_id, email, name, last_used)
SELECT @user_id::bigint, e.email, left(coalesce((@names::text[])[e.i], ''), 200), (@sent::timestamptz[])[e.i]
FROM unnest(@emails::text[]) WITH ORDINALITY AS e(email, i)
ON CONFLICT (user_id, email) DO UPDATE
SET last_used = greatest(mail_other_contacts.last_used, EXCLUDED.last_used),
    name = CASE WHEN mail_other_contacts.name = '' THEN EXCLUDED.name ELSE mail_other_contacts.name END
WHERE mail_other_contacts.last_used < EXCLUDED.last_used
   OR (mail_other_contacts.name = '' AND EXCLUDED.name <> '');

-- Where the reading of a mailbox's Sent folder stands (no row: not begun).
-- name: SentHistory :one
SELECT anchor, messages, done_at FROM mail_sent_history WHERE account_id = $1;

-- One more page read: the place to go on from, and the count.
-- name: SetSentHistory :exec
INSERT INTO mail_sent_history (account_id, anchor, messages) VALUES (@account_id, @anchor, @messages)
ON CONFLICT (account_id) DO UPDATE SET anchor = EXCLUDED.anchor, messages = EXCLUDED.messages;

-- name: FinishSentHistory :exec
INSERT INTO mail_sent_history (account_id, messages, done_at) VALUES (@account_id, @messages, now())
ON CONFLICT (account_id) DO UPDATE SET anchor = '', messages = EXCLUDED.messages, done_at = now();

-- A person switched Other contacts off: what was read is deleted, so the
-- reading starts over if they switch it on again.
-- name: ForgetSentHistory :exec
DELETE FROM mail_sent_history h USING mail_accounts m WHERE m.id = h.account_id AND m.user_id = $1;
