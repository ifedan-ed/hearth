-- Typst bibliographies kept from References (internal/typstbib).

-- name: CreateTypstBib :one
INSERT INTO typst_bibliographies (user_id, file_id, library_id, collection_id, written)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (file_id) DO UPDATE SET user_id = EXCLUDED.user_id, library_id = EXCLUDED.library_id,
    collection_id = EXCLUDED.collection_id, written = EXCLUDED.written, updated_at = now()
RETURNING *;

-- name: TypstBibsByFiles :many
SELECT * FROM typst_bibliographies WHERE file_id = ANY(sqlc.arg(file_ids)::bigint[]) ORDER BY id;

-- name: TypstBib :one
SELECT * FROM typst_bibliographies WHERE id = $1;

-- name: SetTypstBibWritten :exec
UPDATE typst_bibliographies SET written = $2, updated_at = now() WHERE id = $1;

-- name: DeleteTypstBib :exec
DELETE FROM typst_bibliographies WHERE id = $1;
