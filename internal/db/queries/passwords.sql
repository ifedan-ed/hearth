-- Passwords (internal/passwords): accounts on Vaultwarden and settings.

-- name: GetPasswordAccount :one
SELECT * FROM password_accounts WHERE user_id = $1;

-- name: CreatePasswordAccount :one
INSERT INTO password_accounts (user_id, email, vw_id, api_key_sealed, device_id, unlock_with_signin, user_key_sealed)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: SetPasswordSettings :one
UPDATE password_accounts SET unlock_with_signin = $2, user_key_sealed = $3, auto_lock_minutes = $4,
    clipboard_seconds = $5, unlock_needs_two_factor = $6, updated_at = now()
WHERE user_id = $1 RETURNING *;

-- name: DeletePasswordAccount :exec
DELETE FROM password_accounts WHERE user_id = $1;

-- name: PasswordAccountsOf :many
-- The vault sign-in names of these accounts (the people who have a vault),
-- for adding them to an organisation.
SELECT user_id, email FROM password_accounts WHERE user_id = ANY(sqlc.arg(ids)::bigint[]);
