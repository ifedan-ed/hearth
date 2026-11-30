-- name: CreateInvite :one
INSERT INTO invites (email, display_name, group_ids, invited_by, token_hash, days, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, now() + make_interval(days => $6::int))
RETURNING *;

-- name: OpenInviteFor :one
SELECT * FROM invites WHERE email = $1 AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: RevokeInvite :one
UPDATE invites SET revoked_at = now() WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL RETURNING *;

-- name: GetOpenInvite :one
SELECT * FROM invites WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: ListOpenInvites :many
SELECT i.*, coalesce(u.username, '')::text AS inviter_name
FROM invites i LEFT JOIN users u ON u.id = i.invited_by
WHERE i.accepted_at IS NULL AND i.revoked_at IS NULL
ORDER BY i.created_at DESC
LIMIT 500;

-- name: RenewInvite :one
UPDATE invites SET token_hash = $2, sent_at = now(), expires_at = now() + make_interval(days => days)
WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL
RETURNING *;

-- name: InviteByToken :one
SELECT * FROM invites
WHERE token_hash = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now();

-- name: ClaimInvite :one
UPDATE invites SET accepted_at = now()
WHERE token_hash = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()
RETURNING *;

-- name: SetInviteUser :exec
UPDATE invites SET accepted_user = $2 WHERE id = $1;

-- name: ManagedGroups :many
SELECT group_id FROM group_members WHERE user_id = $1 AND manager;

-- name: SetGroupManager :execrows
UPDATE group_members SET manager = $3 WHERE group_id = $1 AND user_id = $2;

-- name: ExistingGroups :many
SELECT id FROM groups WHERE id = ANY(sqlc.arg(ids)::bigint[]);
