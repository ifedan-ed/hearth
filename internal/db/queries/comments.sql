-- Comments with mentions on a table's row or a page (internal/comments).

-- name: CreateThreadComment :one
INSERT INTO comments (kind, target_id, parent_id, author_id, body, mentions)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: GetThreadComment :one
SELECT * FROM comments WHERE id = $1 AND kind = $2 AND target_id = $3;

-- A thing's comments, oldest first, with their authors' names.
-- name: ThreadCommentsOf :many
SELECT c.*, COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS author_name
FROM comments c LEFT JOIN users u ON u.id = c.author_id
WHERE c.kind = $1 AND c.target_id = $2
ORDER BY c.id LIMIT 1000;

-- name: EditThreadComment :one
UPDATE comments SET body = $2, mentions = $3, edited_at = now() WHERE id = $1 RETURNING *;

-- A thread is resolved, or opened again, at its first comment.
-- name: ResolveThread :exec
UPDATE comments SET resolved_by = sqlc.narg(resolved_by), resolved_at = CASE WHEN sqlc.narg(resolved_by)::bigint IS NULL THEN NULL ELSE now() END
WHERE id = $1;

-- name: DeleteThreadComment :exec
DELETE FROM comments WHERE id = $1;

-- name: DeleteThreadCommentsOf :exec
DELETE FROM comments WHERE kind = $1 AND target_id = $2;
