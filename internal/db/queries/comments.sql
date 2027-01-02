-- Comments with mentions on a table's row or a page (internal/comments).

-- name: CreateThreadComment :one
INSERT INTO comments (kind, target_id, parent_id, author_id, body, mentions, held, scores)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *;

-- name: GetThreadComment :one
SELECT * FROM comments WHERE id = $1 AND kind = $2 AND target_id = $3;

-- A thing's latest comments, newest first, with their authors' names, and the
-- first comment of each thread they answer, however old: a reply is shown
-- under it. A held comment is listed for its author and for those who review
-- (managers).
-- name: ThreadCommentsOf :many
WITH latest AS (
    SELECT l.id, l.parent_id FROM comments l
    WHERE l.kind = @kind AND l.target_id = @target_id
      AND (NOT l.held OR l.author_id = @me::bigint OR @reviewer::boolean)
    ORDER BY l.id DESC LIMIT 1000
)
SELECT c.*, COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS author_name
FROM comments c LEFT JOIN users u ON u.id = c.author_id
WHERE c.id IN (SELECT id FROM latest UNION SELECT parent_id FROM latest)
  AND (NOT c.held OR c.author_id = @me::bigint OR @reviewer::boolean)
ORDER BY c.id DESC;

-- name: EditThreadComment :one
UPDATE comments SET body = $2, mentions = $3, held = $4, scores = $5, edited_at = now() WHERE id = $1 RETURNING *;

-- A held comment approved: shown to every reader from now on.
-- name: ReleaseThreadComment :one
UPDATE comments SET held = false, scores = NULL WHERE id = $1 AND held RETURNING *;

-- The reactions on a thing's comments: how many of each, and whether
-- the person asking gave it.
-- name: ReactionsOf :many
SELECT r.comment_id, r.reaction, count(*)::int AS n, bool_or(r.user_id = @me::bigint)::boolean AS mine
FROM comment_reactions r JOIN comments c ON c.id = r.comment_id
WHERE c.kind = @kind AND c.target_id = @target_id
GROUP BY r.comment_id, r.reaction
ORDER BY r.comment_id, min(r.created_at);

-- name: AddReaction :exec
INSERT INTO comment_reactions (comment_id, user_id, reaction) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: RemoveReaction :exec
DELETE FROM comment_reactions WHERE comment_id = $1 AND user_id = $2 AND reaction = $3;

-- A thread is resolved, or opened again, at its first comment.
-- name: ResolveThread :exec
UPDATE comments SET resolved_by = sqlc.narg(resolved_by), resolved_at = CASE WHEN sqlc.narg(resolved_by)::bigint IS NULL THEN NULL ELSE now() END
WHERE id = $1;

-- name: DeleteThreadComment :exec
DELETE FROM comments WHERE id = $1;

-- name: DeleteThreadCommentsOf :exec
DELETE FROM comments WHERE kind = $1 AND target_id = $2;

-- The people comments mention, by id: their user names (as written after
-- @) and names (as shown).
-- name: MentionedPeople :many
SELECT id, username, COALESCE(NULLIF(display_name, ''), username)::text AS name
FROM users WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND kind <> 'remote';
