-- Self-service sign-in: the settings, reset links and accounts people
-- ask for themselves (migration 00204).

-- name: SigninSettings :many
-- No row: never saved, the defaults apply (internal/signinways).
SELECT * FROM signin_settings;

-- name: SaveSigninSettings :one
INSERT INTO signin_settings (id, email_codes, signup, signup_domains, signup_group_ids, guests_join, updated_at)
VALUES (true, $1, $2, $3, $4, $5, now())
ON CONFLICT (id) DO UPDATE SET email_codes = excluded.email_codes, signup = excluded.signup,
    signup_domains = excluded.signup_domains, signup_group_ids = excluded.signup_group_ids,
    guests_join = excluded.guests_join, updated_at = now()
RETURNING *;

-- name: CreatePasswordReset :exec
INSERT INTO password_resets (token_hash, user_id, expires_at) VALUES ($1, $2, $3);

-- One link at a time for an account.
-- name: DropPasswordResets :exec
DELETE FROM password_resets WHERE user_id = $1;

-- name: DropExpiredPasswordResets :exec
DELETE FROM password_resets WHERE expires_at <= now();

-- The account a usable link is for: a member's, still enabled.
-- name: PasswordResetAccount :one
SELECT u.* FROM password_resets r JOIN users u ON u.id = r.user_id
WHERE r.token_hash = $1 AND r.expires_at > now() AND u.disabled_at IS NULL AND u.kind = 'user';

-- Whoever deletes the row uses the link.
-- name: ClaimPasswordReset :one
DELETE FROM password_resets WHERE token_hash = $1 AND expires_at > now() RETURNING user_id;

-- A sign-up waiting for its address: asking again for the same address
-- replaces it, unless it is confirmed already and waits for an admin.
-- name: PutSignup :execrows
INSERT INTO signups (token_hash, browser_hash, username, email, display_name, password_hash, expires_at, webauthn_handle, plan)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (email) DO UPDATE SET token_hash = excluded.token_hash, browser_hash = excluded.browser_hash,
    username = excluded.username, display_name = excluded.display_name, password_hash = excluded.password_hash,
    created_at = now(), expires_at = excluded.expires_at, webauthn_handle = excluded.webauthn_handle,
    plan = excluded.plan, passkey = NULL
WHERE signups.confirmed_at IS NULL;

-- name: DropExpiredSignups :exec
DELETE FROM signups WHERE expires_at <= now();

-- name: SignupByToken :one
SELECT * FROM signups WHERE token_hash = $1 AND confirmed_at IS NULL AND expires_at > now();

-- The link used where accounts are open: the row goes, the account is
-- made in the same transaction.
-- name: ClaimSignup :one
DELETE FROM signups WHERE token_hash = $1 AND confirmed_at IS NULL AND expires_at > now() RETURNING *;

-- The link used where an admin approves each account: the row stays,
-- confirmed, until then, with the passkey made at the link when the
-- sign-up chose one (NULL for a password).
-- name: ConfirmSignup :one
UPDATE signups SET confirmed_at = now(), expires_at = $2, passkey = $3
WHERE token_hash = $1 AND confirmed_at IS NULL AND expires_at > now()
RETURNING *;

-- name: WaitingSignups :many
SELECT * FROM signups WHERE confirmed_at IS NOT NULL AND expires_at > now() ORDER BY confirmed_at;

-- An admin's answer: approved or declined, the row goes.
-- name: TakeWaitingSignup :one
DELETE FROM signups WHERE id = $1 AND confirmed_at IS NOT NULL RETURNING *;

-- The sign-ups a sign-in's name may be (internal/auth signin.go): one
-- not yet confirmed, or one waiting for an admin, by username or
-- address. Asked only when the name is no account's.
-- name: SignupsByLogin :many
SELECT * FROM signups
WHERE (lower(username) = lower(sqlc.arg(login)) OR email = lower(sqlc.arg(login))) AND expires_at > now()
ORDER BY confirmed_at IS NULL, created_at DESC
LIMIT 5;

-- A sign-up waiting for an admin whose passkey a sign-in answered with.
-- name: WaitingSignupByHandle :one
SELECT * FROM signups
WHERE webauthn_handle = $1 AND passkey IS NOT NULL AND confirmed_at IS NOT NULL AND expires_at > now();
