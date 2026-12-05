-- name: CreateAppPassword :one
INSERT INTO app_passwords (user_id, name, token_hash, scope) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: ListAppPasswords :many
SELECT * FROM app_passwords WHERE user_id = $1 ORDER BY created_at DESC;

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
-- name: CreateImportedAppPassword :one
INSERT INTO app_passwords (user_id, name, password_hash, scope) VALUES ($1, $2, $3, 'mail') RETURNING *;

-- A person's imported Mail passwords, checked at a mail sign-in that is
-- none of Hearth's own app passwords (normally one row or none).
-- name: ImportedAppPasswords :many
SELECT * FROM app_passwords WHERE user_id = $1 AND password_hash IS NOT NULL ORDER BY id;

-- name: TouchAppPassword :exec
UPDATE app_passwords SET last_used_at = now(), last_used_ip = $2
WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: DeleteAppPassword :one
DELETE FROM app_passwords WHERE id = $1 AND user_id = $2 RETURNING name;

-- name: DeleteAllAppPasswords :exec
DELETE FROM app_passwords WHERE user_id = $1;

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
