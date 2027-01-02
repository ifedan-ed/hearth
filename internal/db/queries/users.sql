-- name: CreateUser :one
INSERT INTO users (username, email, display_name, password_hash, kind, is_admin, webauthn_handle, created_by, plan)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- A guest's own row becomes a member's (internal/users member.go): never an
-- admin's, the address as it was, and the name, the plan and the passkeys'
-- handle only when new ones are given.
-- name: PromoteGuest :one
UPDATE users SET kind = 'user', username = @username, display_name = coalesce(nullif(@display_name::text, ''), display_name),
    password_hash = @password_hash, password_changed_at = now(), webauthn_handle = coalesce(sqlc.narg(handle)::bytea, webauthn_handle),
    plan = coalesce(nullif(@plan::text, ''), plan), updated_at = now()
WHERE id = @id AND kind = 'guest' AND disabled_at IS NULL
RETURNING *;

-- A person of another server (kind 'remote', migration 00297) is no
-- account: only Talk's own queries know them, and here they are not found.
-- name: GetUser :one
SELECT * FROM users WHERE id = $1 AND kind <> 'remote';

-- name: GetUserForUpdate :one
SELECT * FROM users WHERE id = $1 AND kind <> 'remote' FOR UPDATE;

-- Sign-in accepts the username or the email, in any case.
-- name: FindUserByLogin :one
SELECT * FROM users
WHERE lower(username) = lower(sqlc.arg(login)::text) OR lower(email) = lower(sqlc.arg(login)::text)
ORDER BY (lower(username) = lower(sqlc.arg(login)::text)) DESC
LIMIT 1;

-- name: GetUserByWebauthnHandle :one
SELECT * FROM users WHERE webauthn_handle = $1;

-- name: ListUsers :many
SELECT * FROM users
WHERE kind <> 'remote' AND position(lower(sqlc.arg(words)::text) IN lower(username || ' ' || coalesce(email, '') || ' ' || display_name)) > 0
ORDER BY lower(username)
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: CountUsers :one
SELECT count(*) FROM users
WHERE kind <> 'remote' AND position(lower(sqlc.arg(words)::text) IN lower(username || ' ' || coalesce(email, '') || ' ' || display_name)) > 0;

-- name: CountActiveAdmins :one
SELECT count(*) FROM users WHERE is_admin AND disabled_at IS NULL;

-- name: ActiveAdminIDs :many
-- Who hears of a server problem as it happens (the virus scanner's outage).
SELECT id FROM users WHERE is_admin AND disabled_at IS NULL ORDER BY id;

-- People a member may pick (to share with, to add to a team): enabled
-- accounts found by name. Guests are found only by their exact username or
-- email, so the directory never lists them but they can still be let in.
-- name: SearchPeople :many
SELECT id, username, display_name, kind FROM users
WHERE disabled_at IS NULL
  AND (lower(username) = lower(sqlc.arg(q)::text)
       OR lower(coalesce(email, '')) = lower(sqlc.arg(q)::text)
       OR (kind = 'user' AND (starts_with(lower(username), lower(sqlc.arg(q)::text))
                              OR strpos(lower(display_name), lower(sqlc.arg(q)::text)) > 0)))
ORDER BY lower(username), id
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- A person's own profile edit: the display name, and the address only
-- to take it away (clear). A new address is never written here: it is
-- confirmed first (SetConfirmedEmail; internal/auth emailchange.go).
-- name: UpdateOwnProfile :one
-- An address taken away takes the reset links mailed to it along.
WITH links AS (DELETE FROM password_resets WHERE user_id = sqlc.arg(id) AND sqlc.arg(clear)::bool)
UPDATE users SET display_name = sqlc.arg(display_name), updated_at = now(),
    email = CASE WHEN sqlc.arg(clear)::bool THEN NULL ELSE users.email END,
    email_code_at = CASE WHEN sqlc.arg(clear)::bool THEN NULL ELSE users.email_code_at END
WHERE users.id = sqlc.arg(id) RETURNING *;

-- Whether another account holds this address.
-- name: EmailTaken :one
SELECT EXISTS (SELECT 1 FROM users WHERE lower(email) = lower(sqlc.arg(email)::text) AND id <> sqlc.arg(id)::bigint);

-- The address a member proved with the code mailed to it. Emailed codes
-- (email_code_at) stay on: the proof they need is the one just given.
-- The reset links mailed to the address before stop working.
-- name: SetConfirmedEmail :execrows
WITH links AS (DELETE FROM password_resets WHERE user_id = sqlc.arg(id))
UPDATE users SET email = sqlc.arg(email)::text, updated_at = now() WHERE users.id = sqlc.arg(id) AND users.kind = 'user';

-- The trusted write of a name and address: an admin's tools and the
-- directory (SCIM), never a person's own request (UpdateOwnProfile).
-- name: UpdateProfile :one
-- A changed address is no longer proven for emailed codes
-- (email_code_at; docs/plans/organisations.md, O2), and the reset links
-- mailed to the one before stop working.
WITH links AS (DELETE FROM password_resets r USING users u
    WHERE r.user_id = $1 AND u.id = $1 AND lower(u.email) IS DISTINCT FROM lower($3))
UPDATE users SET display_name = $2, email = $3, updated_at = now(),
    email_code_at = CASE WHEN lower(users.email) IS DISTINCT FROM lower($3) THEN NULL ELSE users.email_code_at END
WHERE users.id = $1 RETURNING *;

-- name: SetPassword :exec
-- A reset link still in a mailbox does not set another password later.
WITH links AS (DELETE FROM password_resets WHERE user_id = $1)
UPDATE users SET password_hash = $2, password_changed_at = now(), updated_at = now() WHERE users.id = $1;

-- A rehash on sign-in keeps password_changed_at: the password did not change.
-- name: RehashPassword :exec
UPDATE users SET password_hash = $2 WHERE id = $1;

-- name: SetUserAdmin :exec
UPDATE users SET is_admin = $2, updated_at = now() WHERE id = $1;

-- name: SetUserDisabled :exec
-- An admin's change: whatever disabled the account before, it is now the
-- admin's word (disabled_by cleared). Enabling an account waiting to be
-- deleted undoes the deletion (deleted_at cleared).
UPDATE users SET disabled_at = CASE WHEN sqlc.arg(disabled)::boolean THEN now() END, disabled_by = NULL,
    deleted_at = CASE WHEN sqlc.arg(disabled)::boolean THEN deleted_at END, updated_at = now() WHERE id = $1;

-- name: SwitchedOffIdle :one
-- Whether Hearth itself disabled the account last (the daily round of idle
-- guests, recorded under no name), not an admin.
SELECT coalesce((SELECT actor_id IS NULL AND actor_name = '' FROM audit_log
    WHERE action = 'admin.user_disabled' AND target_type = 'user' AND target_id = sqlc.arg(id)::bigint::text
    ORDER BY at DESC, id DESC LIMIT 1), false)::boolean;

-- name: MarkUserDeleted :one
-- An account deleted under a retention policy (users.Delete): disabled by
-- the admin's word and marked, the first deletion's time kept.
UPDATE users SET disabled_at = coalesce(disabled_at, now()), disabled_by = NULL,
    deleted_at = coalesce(deleted_at, now()), updated_at = now()
WHERE id = $1 RETURNING deleted_at::timestamptz;

-- name: UsersWaitingDeletion :many
-- Accounts deleted under a retention policy, for the daily round that
-- removes them once their kept days have passed.
SELECT id, username, deleted_at::timestamptz AS deleted_at FROM users WHERE deleted_at IS NOT NULL ORDER BY id;

-- name: DisableByProvider :execrows
-- The organisation's provider no longer knows the person (internal/sso):
-- disabled, marked as the provider's doing. An account already disabled
-- (by an admin or before) is left as it is.
UPDATE users SET disabled_at = now(), disabled_by = 'provider', updated_at = now()
WHERE id = $1 AND disabled_at IS NULL;

-- name: EnableByProvider :execrows
-- The provider knows the person again: only its own disabling is undone.
UPDATE users SET disabled_at = NULL, disabled_by = NULL, updated_at = now()
WHERE id = $1 AND disabled_by = 'provider';

-- name: DeleteUser :exec
DELETE FROM users WHERE id = $1;

-- name: TouchLogin :exec
UPDATE users SET last_login_at = now() WHERE id = $1;

-- name: SetTOTPPending :exec
UPDATE users SET totp_pending_enc = $2 WHERE id = $1;

-- name: EnableTOTP :exec
UPDATE users SET totp_secret_enc = totp_pending_enc, totp_pending_enc = NULL, totp_enabled_at = now(), totp_last_step = $2
WHERE id = $1 AND totp_pending_enc IS NOT NULL;

-- name: DisableTOTP :exec
UPDATE users SET totp_secret_enc = NULL, totp_pending_enc = NULL, totp_enabled_at = NULL, totp_last_step = 0 WHERE id = $1;

-- Marks a TOTP time step as used; no row back means it already was (a
-- replayed code), checked and set in one statement.
-- name: UseTOTPStep :execrows
UPDATE users SET totp_last_step = sqlc.arg(step) WHERE id = $1 AND totp_last_step < sqlc.arg(step);

-- Serialises changes that could leave no active admin (disable, demote,
-- delete): taken first in such a transaction, then the count is checked.
-- name: LockAdmins :exec
SELECT pg_advisory_xact_lock(7300001);

-- The account with this username exactly (any case), never an email:
-- for commands that act on one named account.
-- name: GetUserByUsername :one
SELECT * FROM users WHERE lower(username) = lower(sqlc.arg(username)::text);

-- Guests with no sign-in since the cut (or made before it and never
-- signed in), still switched on: for the daily switch-off.
-- name: IdleGuests :many
SELECT id, username, email FROM users
WHERE kind = 'guest' AND disabled_at IS NULL AND coalesce(last_login_at, created_at) < sqlc.arg(cut)::timestamptz
ORDER BY id;

-- The people who share something with a person directly, to tell them
-- when that person (a guest) is switched off.
-- name: SharersWithUser :many
SELECT DISTINCT owner_id FROM shares WHERE with_user_id = $1;

-- An account's plan (internal/signup; users.plan).
-- name: SetUserPlan :exec
UPDATE users SET plan = $2 WHERE id = $1;
