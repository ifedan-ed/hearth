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
-- the admin's (DeleteNativeMailAccount).
-- name: DeleteMailAccount :execrows
DELETE FROM mail_accounts WHERE id = $1 AND user_id = $2 AND NOT native;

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

-- Accounts whose mail is indexed, for the indexer: everyone's unless the
-- person switched mail search off (no row is the default, on).
-- name: SemanticMailAccounts :many
SELECT a.id, a.user_id FROM mail_accounts a LEFT JOIN mail_prefs p ON p.user_id = a.user_id
WHERE coalesce(p.semantic, true) AND NOT a.needs_signin ORDER BY a.id;

-- name: MailOAuthClient :one
SELECT client_id FROM mail_oauth_clients WHERE issuer = $1;

-- name: SaveMailOAuthClient :exec
INSERT INTO mail_oauth_clients (issuer, client_id) VALUES ($1, $2)
ON CONFLICT (issuer) DO UPDATE SET client_id = EXCLUDED.client_id;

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
