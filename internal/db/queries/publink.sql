-- Public links (internal/publink): one table for every kind of thing
-- shown to anyone holding the link.

-- name: CreatePublicLink :one
INSERT INTO public_links (token, kind, target_id, password_hash, expires_at, created_by)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: PublicLinkByToken :one
SELECT * FROM public_links WHERE token = $1;

-- name: PublicLinksOf :many
SELECT * FROM public_links WHERE kind = $1 AND target_id = $2 ORDER BY id;

-- name: DeletePublicLink :execrows
DELETE FROM public_links WHERE id = $1 AND kind = $2 AND target_id = $3;

-- name: DeletePublicLinksOf :exec
DELETE FROM public_links WHERE kind = $1 AND target_id = $2;
