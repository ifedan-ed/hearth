-- name: CreateGroup :one
INSERT INTO groups (name) VALUES ($1) RETURNING *;

-- name: GetGroup :one
SELECT * FROM groups WHERE id = $1;

-- name: RenameGroup :exec
UPDATE groups SET name = $2 WHERE id = $1;

-- name: DeleteGroup :exec
DELETE FROM groups WHERE id = $1;

-- name: ListGroups :many
SELECT g.*, (SELECT count(*) FROM group_members m WHERE m.group_id = g.id)::bigint AS members
FROM groups g ORDER BY lower(g.name);

-- name: AddGroupMember :exec
INSERT INTO group_members (group_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: RemoveGroupMember :exec
DELETE FROM group_members WHERE group_id = $1 AND user_id = $2;

-- name: ListGroupMembers :many
SELECT u.id, u.username, u.display_name, m.manager FROM group_members m JOIN users u ON u.id = m.user_id
WHERE m.group_id = $1 ORDER BY lower(u.username);

-- name: GroupsOfUser :many
SELECT g.id, g.name FROM group_members m JOIN groups g ON g.id = m.group_id
WHERE m.user_id = $1 ORDER BY lower(g.name);

-- name: GroupsOfUsers :many
SELECT m.user_id, g.id, g.name, m.manager FROM group_members m JOIN groups g ON g.id = m.group_id
WHERE m.user_id = ANY(sqlc.arg(user_ids)::bigint[]) ORDER BY lower(g.name);
