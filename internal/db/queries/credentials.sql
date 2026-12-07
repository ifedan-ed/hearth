-- mailbox_id: the one mailbox of the person's a Mail password opens
-- (NULL: every mailbox they own, and for a Files and DAV password).
-- device: made for a device's own accounts (a phone profile, Android's
-- account; migration 00206): listed as the device, not as a password.
-- name: CreateAppPassword :one
INSERT INTO app_passwords (user_id, name, token_hash, scope, mailbox_id, device) VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- Hearth's own sign-ins to the person's mailboxes for web Mail (own_use,
-- internal/mailprov webaccess.go) are not theirs to see or revoke: never
-- listed, and neither are a device's own (device: ListDeviceAppPasswords).
-- mailbox: the address of the one mailbox a bound password opens ('' for
-- one that is not bound).
-- name: ListAppPasswords :many
SELECT a.*, coalesce(p.address, '')::text AS mailbox
FROM app_passwords a LEFT JOIN mail_provisioned p ON p.id = a.mailbox_id
WHERE a.user_id = $1 AND NOT a.own_use AND NOT a.device ORDER BY a.created_at DESC;

-- The passwords of a person's devices' own accounts (phone profiles,
-- Android's account), one per device setup, newest first.
-- name: ListDeviceAppPasswords :many
SELECT * FROM app_passwords WHERE user_id = $1 AND device ORDER BY created_at DESC;

-- One of a person's app passwords by id (the native app's view of the
-- password it made for the system's contacts and calendars).
-- name: GetAppPassword :one
SELECT * FROM app_passwords WHERE id = $1 AND user_id = $2;

-- name: FindAppPassword :one
SELECT * FROM app_passwords WHERE token_hash = $1;

-- Last use is written at most once a minute per app password: a sync
-- client makes many requests, and each one need not cost a write.
-- A mail password imported from the mail server (migration 00199; auth
-- ImportMailPassword): an ordinary Mail app password whose secret is kept
-- as the server's Argon2id hash instead of a token hash.
-- mailbox_id: the mailbox it was the password of (migration 00203); it
-- opens that mailbox only.
-- name: CreateImportedAppPassword :one
INSERT INTO app_passwords (user_id, name, password_hash, scope, mailbox_id) VALUES ($1, $2, $3, 'mail', $4) RETURNING *;

-- A person's imported Mail passwords that open this mailbox, checked at a
-- mail sign-in that is none of Hearth's own app passwords (normally one
-- row or none): the one imported from that mailbox, and any from before
-- passwords were bound to a mailbox (mailbox_id NULL).
-- name: ImportedAppPasswords :many
SELECT * FROM app_passwords
WHERE user_id = $1 AND password_hash IS NOT NULL AND (mailbox_id IS NULL OR mailbox_id = sqlc.arg(mailbox)::bigint) ORDER BY id;

-- Hearth's own sign-in to a mailbox assigned to the person, for web Mail:
-- a Mail app password bound to that mailbox, never listed.
-- name: CreateMailboxAppPassword :one
INSERT INTO app_passwords (user_id, name, token_hash, scope, mailbox_id, own_use) VALUES ($1, $2, $3, 'mail', $4, true) RETURNING *;

-- Hearth's own sign-ins to a mailbox, all but one (keep; 0: all): the
-- mailbox moved to another person, or its connection got a new one.
-- name: DeleteMailboxWebPasswords :exec
DELETE FROM app_passwords WHERE mailbox_id = $1 AND own_use AND id <> sqlc.arg(keep)::bigint;

-- The mailbox moved to another person: its imported password, the one
-- its mail programs sign in with, is the new owner's from now, under a
-- name that says which mailbox it opens.
-- name: MoveMailboxPasswords :execrows
UPDATE app_passwords SET user_id = $2, name = $3 WHERE mailbox_id = $1 AND password_hash IS NOT NULL;

-- The mailbox left its person (moved or unassigned): the Mail passwords
-- they made for that one mailbox go; the imported one is the mailbox's
-- and moves with it (MoveMailboxPasswords).
-- name: DeleteMailboxOwnPasswords :exec
DELETE FROM app_passwords WHERE mailbox_id = $1 AND token_hash IS NOT NULL;

-- name: TouchAppPassword :exec
UPDATE app_passwords SET last_used_at = now(), last_used_ip = $2
WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- device: a device's own password (removed with its setup) or a listed
-- one; the other kind is not found.
-- name: DeleteAppPassword :one
DELETE FROM app_passwords WHERE id = $1 AND user_id = $2 AND NOT own_use AND device = sqlc.arg(device)::boolean RETURNING name;

-- Every device's password (a wipe, an admin's password reset). Hearth's
-- own sign-ins to the person's mailboxes are no device's: they stay.
-- name: DeleteAllAppPasswords :exec
DELETE FROM app_passwords WHERE user_id = $1 AND NOT own_use;

-- name: DeleteBackupCodes :exec
DELETE FROM backup_codes WHERE user_id = $1;

-- New codes are version 2 (migration 00143; auth security.go).
-- name: InsertBackupCode :exec
INSERT INTO backup_codes (user_id, code_hash, version) VALUES ($1, $2, 2);

-- A typed code is hashed both ways and each hash is held against rows of
-- its own version only: the row's marker decides the rule, never a guess
-- from what was typed.
-- name: UseBackupCode :execrows
UPDATE backup_codes SET used_at = now()
WHERE user_id = sqlc.arg(user_id) AND used_at IS NULL
  AND ((version = 1 AND code_hash = sqlc.arg(hash_v1)::bytea) OR (version = 2 AND code_hash = sqlc.arg(hash_v2)::bytea));

-- name: CountBackupCodes :one
SELECT count(*) FILTER (WHERE used_at IS NULL)::bigint AS unused, count(*)::bigint AS total FROM backup_codes WHERE user_id = $1;

-- name: CreatePasskey :one
INSERT INTO passkeys (user_id, credential_id, name, data) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: ListPasskeys :many
SELECT * FROM passkeys WHERE user_id = $1 ORDER BY created_at;

-- name: FindPasskey :one
SELECT * FROM passkeys WHERE credential_id = $1;

-- name: UpdatePasskeyUse :exec
UPDATE passkeys SET data = $2, last_used_at = now() WHERE id = $1;

-- name: RenamePasskey :execrows
UPDATE passkeys SET name = $3 WHERE id = $1 AND user_id = $2;

-- name: DeletePasskey :one
DELETE FROM passkeys WHERE id = $1 AND user_id = $2 RETURNING name;

-- name: DeleteAllPasskeys :exec
DELETE FROM passkeys WHERE user_id = $1;

-- name: UsersWithPasskeys :many
SELECT DISTINCT user_id FROM passkeys WHERE user_id = ANY(sqlc.arg(user_ids)::bigint[]);

-- One app password by its id alone: Hearth's own sign-in to a mailbox
-- that did not connect (internal/mailprov webaccess.go).
-- name: DeleteAppPasswordByID :exec
DELETE FROM app_passwords WHERE id = $1 AND own_use;
