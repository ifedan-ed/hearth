-- The native mailbox first, then the rest in the order they were added.
-- name: MailAccounts :many
SELECT * FROM mail_accounts WHERE user_id = $1 ORDER BY native DESC, position, id;

-- name: MailAccount :one
SELECT * FROM mail_accounts WHERE id = $1 AND user_id = $2;

-- name: MailAccountByID :one
SELECT * FROM mail_accounts WHERE id = $1;

-- Every account, for the watcher and the jobs (not shown to anyone).
-- name: AllMailAccounts :many
SELECT * FROM mail_accounts ORDER BY id;

-- The connected mailboxes at these addresses (lower case), whoever owns
-- them: a group mailbox's members changed (mailapp MembersChanged).
-- name: MailAccountsByUsername :many
SELECT * FROM mail_accounts WHERE lower(username) = ANY($1::text[]) AND kind = 'jmap' ORDER BY id;

-- Add an account, or renew the same login on the same server.
-- name: UpsertMailAccount :one
-- The colour is the new row's only; signing in again keeps the one chosen.
INSERT INTO mail_accounts (user_id, kind, auth, server, username, settings, secret, colour, position)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8,
        (SELECT coalesce(max(position) + 1, 0) FROM mail_accounts WHERE user_id = $1))
ON CONFLICT (user_id, kind, lower(server), lower(username))
DO UPDATE SET auth = EXCLUDED.auth, settings = EXCLUDED.settings, secret = EXCLUDED.secret,
              error = '', needs_signin = false, updated_at = now()
RETURNING *;

-- The sealed secret is bound to the row id, so a new row is written with
-- a placeholder and sealed right after.
-- name: SetMailSecret :exec
UPDATE mail_accounts SET secret = $2, updated_at = now() WHERE id = $1;

-- name: SetMailAccountState :exec
UPDATE mail_accounts SET error = $2, needs_signin = $3, updated_at = now() WHERE id = $1;

-- name: SetMailSettings :exec
UPDATE mail_accounts SET settings = $2, updated_at = now() WHERE id = $1;

-- A person removes their additional mailboxes only; the native one is
-- the admin's (DeleteNativeMailAccount), and one Hearth connected for a
-- mailbox assigned to them goes with the assignment (DeleteOwnedMailAccount).
-- name: DeleteMailAccount :execrows
DELETE FROM mail_accounts WHERE id = $1 AND user_id = $2 AND NOT native AND NOT owned;

-- The connection Hearth made for a mailbox assigned to the person, by its
-- address (lower case): the mailbox was moved away or unassigned.
-- name: DeleteOwnedMailAccount :many
DELETE FROM mail_accounts WHERE user_id = $1 AND kind = 'jmap' AND lower(username) = sqlc.arg(address)::text RETURNING id;

-- Mark a connection as Hearth's own for a mailbox assigned to the person.
-- name: SetMailOwned :exec
UPDATE mail_accounts SET owned = true, updated_at = now() WHERE id = $1 AND user_id = $2;

-- The person takes a mailbox out of their Mail's lists, or puts it back.
-- name: SetMailHidden :execrows
UPDATE mail_accounts SET hidden = $3, updated_at = now() WHERE id = $1 AND user_id = $2;

-- The person's own order of their mailboxes: every id given takes its
-- place in the list; another person's id writes nothing.
-- name: SetMailPositions :execrows
UPDATE mail_accounts a SET position = o.ord::int, updated_at = now()
FROM unnest(sqlc.arg(ids)::bigint[]) WITH ORDINALITY AS o(id, ord)
WHERE a.id = o.id AND a.user_id = sqlc.arg(user_id);

-- Whether the person has a native mailbox, and whether this address is
-- already connected and signed in for them (lower case; a connection
-- that needs signing in again counts as none: it is renewed): what
-- assigning a mailbox asks before it connects it.
-- name: MailConnectionOf :one
SELECT EXISTS (SELECT 1 FROM mail_accounts m WHERE m.user_id = sqlc.arg(user_id) AND m.native)::bool AS has_native,
       coalesce((SELECT m.id FROM mail_accounts m WHERE m.user_id = sqlc.arg(user_id) AND m.kind = 'jmap'
                 AND lower(m.username) = sqlc.arg(address)::text AND NOT m.needs_signin ORDER BY m.id LIMIT 1), 0)::bigint AS account_id;

-- name: DeleteNativeMailAccount :one
DELETE FROM mail_accounts WHERE user_id = $1 AND native RETURNING id;

-- name: SetMailColour :execrows
UPDATE mail_accounts SET colour = $3, updated_at = now() WHERE id = $1 AND user_id = $2;

-- Make one mailbox the person's native one (no other stays native).
-- name: ClearMailNative :exec
UPDATE mail_accounts SET native = false, updated_at = now() WHERE user_id = $1 AND native AND id <> $2;

-- name: SetMailNative :exec
UPDATE mail_accounts SET native = true, updated_at = now() WHERE id = $1 AND user_id = $2;

-- name: MailPrefs :one
SELECT * FROM mail_prefs WHERE user_id = $1;

-- name: SetMailView :exec
INSERT INTO mail_prefs (user_id, view) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET view = EXCLUDED.view, updated_at = now();

-- name: SetMailSemantic :exec
INSERT INTO mail_prefs (user_id, semantic) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET semantic = EXCLUDED.semantic, updated_at = now();

-- Which invitations arriving by mail go into Hearth Calendar unanswered
-- ('known', 'always', 'never'; internal/mailapp arrivals.go).
-- name: SetMailInvitations :exec
INSERT INTO mail_prefs (user_id, invitations) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET invitations = EXCLUDED.invitations, updated_at = now();

-- Accounts whose mail is indexed, for the indexer: everyone's unless the
-- person switched mail search off (no row is the default, on).
-- name: SemanticMailAccounts :many
SELECT a.id, a.user_id FROM mail_accounts a LEFT JOIN mail_prefs p ON p.user_id = a.user_id
WHERE coalesce(p.semantic, true) AND NOT a.needs_signin ORDER BY a.id;

-- name: PutMailBlob :exec
INSERT INTO mail_blobs (key, data, expires_at) VALUES ($1, $2, $3)
ON CONFLICT (key) DO UPDATE SET data = EXCLUDED.data, expires_at = EXCLUDED.expires_at;

-- name: MailBlob :one
SELECT data FROM mail_blobs WHERE key = $1 AND expires_at > now();

-- name: PurgeMailBlobs :execrows
DELETE FROM mail_blobs WHERE expires_at <= now();

-- name: MailSignatures :many
SELECT s.account_id, s.email, s.html, s.on_new, s.on_reply, s.position, s.updated_at
FROM mail_signatures s JOIN mail_accounts a ON a.id = s.account_id
WHERE a.user_id = $1 ORDER BY s.account_id, s.email;

-- A signature is saved only for one of the person's own mailboxes: the
-- join makes another's id write nothing.
-- name: SaveMailSignature :execrows
INSERT INTO mail_signatures (account_id, email, html, on_new, on_reply, position)
SELECT a.id, sqlc.arg(email), sqlc.arg(html), sqlc.arg(on_new), sqlc.arg(on_reply), sqlc.arg(position)
FROM mail_accounts a WHERE a.id = sqlc.arg(account_id) AND a.user_id = sqlc.arg(user_id)
ON CONFLICT (account_id, email) DO UPDATE SET html = EXCLUDED.html, on_new = EXCLUDED.on_new,
    on_reply = EXCLUDED.on_reply, position = EXCLUDED.position, updated_at = now();

-- Copy a server's own signature once: nothing happens when a row exists.
-- name: AdoptMailSignature :execrows
INSERT INTO mail_signatures (account_id, email, html)
SELECT a.id, sqlc.arg(email), sqlc.arg(html)
FROM mail_accounts a WHERE a.id = sqlc.arg(account_id) AND a.user_id = sqlc.arg(user_id)
ON CONFLICT (account_id, email) DO NOTHING;

-- name: AddMailSignaturePicture :exec
INSERT INTO mail_signature_pictures (id, user_id, mime, data) VALUES ($1, $2, $3, $4);

-- name: MailSignaturePicture :one
SELECT mime, data FROM mail_signature_pictures WHERE id = $1 AND user_id = $2;

-- name: CountMailSignaturePictures :one
SELECT count(*) FROM mail_signature_pictures WHERE user_id = $1;

-- Pictures no signature of the person's uses any more, older than an
-- hour (one just uploaded may be waiting for its signature's Save).
-- name: DropUnusedMailSignaturePictures :execrows
DELETE FROM mail_signature_pictures p
WHERE p.user_id = sqlc.arg(user_id) AND p.created_at < now() - interval '1 hour'
  AND NOT (p.id::text = ANY (sqlc.arg(used)::text[]));

-- name: SetMailComposePrefs :exec
INSERT INTO mail_prefs (user_id, compose_font, compose_size) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET compose_font = EXCLUDED.compose_font, compose_size = EXCLUDED.compose_size, updated_at = now();

-- The channel to Hearth Mail (internal/mailchannel) and Mail's recipient
-- suggestions: who a mailbox address belongs to, and the directory.

-- name: MailboxOwners :many
-- The members (enabled, never guests) a mailbox address may belong to, by
-- how: 'assigned' the member the mailbox is assigned to (mail_provisioned:
-- made for them, linked by the reconcile, or assigned by an admin; with
-- its row's id), 'native' the member whose native mailbox it is (one an
-- admin connected by hand), 'email' the member whose account address it
-- is. internal/mailapp owner.go picks, in that order. A mailbox assigned
-- to one person is never another's by a native row left behind: the
-- assignment is the admin's word. Every arm is an index lookup
-- (mail_provisioned's address, mail_accounts_native_address,
-- users_email_lower). lower() here only finds the candidates: Go keeps a
-- row only when the stored address, folded A to Z alone (pim.FoldAddress),
-- equals the address asked, so a stored lookalike (the Kelvin sign, which
-- lower() turns into "k") never matches a plain address, nor the other way.
SELECT u.id, u.username, u.email, u.display_name, 'assigned'::text AS how, p.address::text AS stored, p.id AS mailbox_id
FROM mail_provisioned p JOIN users u ON u.id = p.user_id
WHERE p.address = lower(@address::text) AND p.delete_at IS NULL AND u.kind = 'user' AND u.disabled_at IS NULL
UNION ALL
SELECT u.id, u.username, u.email, u.display_name, 'native'::text AS how, m.username::text AS stored, 0::bigint AS mailbox_id
FROM mail_accounts m JOIN users u ON u.id = m.user_id
WHERE m.native AND lower(m.username) = lower(@address::text) AND u.kind = 'user' AND u.disabled_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM mail_provisioned p WHERE p.address = lower(@address::text) AND p.user_id IS NOT NULL AND p.user_id <> m.user_id)
UNION ALL
SELECT u.id, u.username, u.email, u.display_name, 'email'::text AS how, u.email::text AS stored, 0::bigint AS mailbox_id
FROM users u
WHERE lower(u.email) = lower(@address::text) AND u.kind = 'user' AND u.disabled_at IS NULL;

-- name: NativeMailboxOf :many
-- A member's own (native) mailbox address, lower case (at most one row:
-- mail_accounts_native): the first name a mail program's app password is
-- sent under, and the default sender.
SELECT lower(username)::text AS address FROM mail_accounts WHERE user_id = $1 AND native;

-- name: OwnMailboxesOf :many
-- Every mailbox address that is a member's own, lower case: their native
-- mailbox and the mailboxes assigned to them. A Mail app password of
-- theirs is taken under any of these names.
SELECT lower(m.username)::text AS address FROM mail_accounts m WHERE m.user_id = $1 AND m.native
UNION
SELECT p.address::text AS address FROM mail_provisioned p WHERE p.user_id = $1 AND p.delete_at IS NULL;

-- name: DirectoryAddresses :many
-- Which of these addresses belong to a member: their native mailbox, a
-- mailbox assigned to them or their account address. The spam filter's "sender is someone here". The
-- stored address as it is: lower() only finds the candidates, and Go
-- compares each folded A to Z alone (see MailboxOwners).
SELECT m.username::text AS address
FROM mail_accounts m JOIN users u ON u.id = m.user_id
WHERE m.native AND lower(m.username) = ANY(@addresses::text[]) AND u.kind = 'user' AND u.disabled_at IS NULL
UNION
SELECT p.address::text AS address
FROM mail_provisioned p JOIN users u ON u.id = p.user_id
WHERE p.address = ANY(@addresses::text[]) AND p.delete_at IS NULL AND u.kind = 'user' AND u.disabled_at IS NULL
UNION
SELECT u.email::text AS address
FROM users u
WHERE lower(u.email) = ANY(@addresses::text[]) AND u.kind = 'user' AND u.disabled_at IS NULL;

-- name: DirectoryPeople :many
-- Members (enabled, never guests) with a mail address, found by the words
-- typed (lower case): a word of the name, the username or the address
-- starting with them first, then names merely holding them. The address
-- is the native mailbox's, else the account's. Unlike SearchPeople this
-- hands out addresses: it is the directory of a mail program, shown to
-- members only.
SELECT u.id, u.display_name, u.username, lower(coalesce(m.username, u.email))::text AS address
FROM users u LEFT JOIN mail_accounts m ON m.user_id = u.id AND m.native
WHERE u.kind = 'user' AND u.disabled_at IS NULL AND coalesce(m.username, u.email) IS NOT NULL
  AND (strpos(lower(u.display_name), @query::text) > 0
       OR strpos(lower(u.username), @query::text) = 1
       OR strpos(lower(coalesce(m.username, u.email)), @query::text) = 1)
ORDER BY (strpos(' ' || lower(u.display_name), ' ' || @query::text) > 0
          OR strpos(lower(u.username), @query::text) = 1
          OR strpos(lower(coalesce(m.username, u.email)), @query::text) = 1) DESC,
         lower(u.display_name), u.id
LIMIT @lim;

-- name: MailSaveRules :many
-- A person's attachment-saving rules, for Mail settings.
SELECT * FROM mail_save_rules WHERE user_id = $1 ORDER BY sender, account_id;

-- name: MailSaveRulesFor :many
-- The rules of one mailbox for the senders of newly arrived mail (the
-- watcher; the unique index on account_id, sender).
SELECT * FROM mail_save_rules WHERE account_id = $1 AND sender = ANY(@senders::text[]);

-- name: MailSaveRule :one
SELECT * FROM mail_save_rules WHERE id = $1;

-- name: PutMailSaveRule :one
-- One rule per mailbox and sender: saving again moves it to the new folder.
INSERT INTO mail_save_rules (user_id, account_id, sender, folder_id) VALUES ($1, $2, $3, $4)
ON CONFLICT (account_id, sender) DO UPDATE SET folder_id = EXCLUDED.folder_id
RETURNING *;

-- name: DeleteMailSaveRule :execrows
DELETE FROM mail_save_rules WHERE id = $1 AND user_id = $2;

-- Where the watcher stands in a mailbox (internal/mailapp watch.go).
-- name: MailWatch :one
SELECT email_state, newest_at, newest_id FROM mail_watch WHERE account_id = $1;

-- name: SetMailWatch :exec
INSERT INTO mail_watch (account_id, email_state, newest_at, newest_id) VALUES (@account_id, @email_state, @newest_at, @newest_id)
ON CONFLICT (account_id) DO UPDATE SET email_state = EXCLUDED.email_state, newest_at = EXCLUDED.newest_at, newest_id = EXCLUDED.newest_id;
