-- Invitations between servers (internal/talk invites.go; migration 00300).

-- name: AddServerInvite :one
INSERT INTO server_invites (token, user_id, expires_at) VALUES ($1, $2, $3) RETURNING *;

-- name: DropOldServerInvites :exec
DELETE FROM server_invites WHERE expires_at < now();

-- A person's invitations nobody has accepted yet.
-- name: OpenServerInvites :many
SELECT * FROM server_invites WHERE user_id = $1 AND accepted_by IS NULL AND expires_at > now() ORDER BY id DESC;

-- name: DeleteServerInvite :execrows
DELETE FROM server_invites WHERE id = $1 AND user_id = $2 AND accepted_by IS NULL;

-- An invitation that is still good, with who made it.
-- name: ServerInvite :one
SELECT i.id, i.user_id, i.accepted_by, u.username, u.display_name, coalesce(u.email, '')::text AS email
FROM server_invites i JOIN users u ON u.id = i.user_id
WHERE i.token = $1 AND i.expires_at > now() AND u.disabled_at IS NULL;

-- Taken by the first who accepts it; the same person may do so again.
-- name: TakeServerInvite :execrows
UPDATE server_invites SET accepted_by = @far_id WHERE id = @id AND (accepted_by IS NULL OR accepted_by = @far_id);

-- The people of other servers a person is in touch with, by name or
-- address: those they chat with, and those one of the two invited.
-- name: ServerContacts :many
SELECT u.id, u.username, u.display_name, c.state, count(*) OVER () AS total FROM talk_contacts c JOIN users u ON u.id = c.far_id
WHERE c.user_id = @user_id AND c.state IN ('accepted', 'known')
  AND (@q::text = '' OR strpos(lower(u.display_name), lower(@q::text)) > 0 OR strpos(lower(u.username), lower(@q::text)) > 0)
ORDER BY lower(coalesce(nullif(u.display_name, ''), u.username)), u.id LIMIT @lim OFFSET @off;

-- name: DropKnownContact :execrows
DELETE FROM talk_contacts WHERE user_id = @user_id AND far_id = @far_id AND state = 'known';
