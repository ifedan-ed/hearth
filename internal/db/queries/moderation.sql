-- The admins' settings for moderating comments (internal/moderation).

-- name: GetCommentModeration :one
SELECT * FROM comment_moderation WHERE id;

-- name: SetCommentModeration :one
UPDATE comment_moderation SET enabled = $1, model = $2, thresholds = $3, if_down = $4, updated_at = now()
WHERE id RETURNING *;
