-- Co-editing of Typst documents (internal/typstlive).

-- name: TypstLive :one
SELECT * FROM typst_live WHERE file_id = $1;

-- name: LockTypstLive :one
SELECT * FROM typst_live WHERE file_id = $1 FOR UPDATE;

-- name: StartTypstLive :exec
INSERT INTO typst_live (file_id, epoch, text, base_text, base_etag)
VALUES (sqlc.arg(file_id), sqlc.arg(epoch), sqlc.arg(text), sqlc.arg(text), sqlc.arg(base_etag))
ON CONFLICT (file_id) DO NOTHING;

-- name: AddTypstLiveUpdate :exec
INSERT INTO typst_live_updates (file_id, version, client_id, changes) VALUES ($1, $2, $3, $4);

-- name: SetTypstLiveText :exec
UPDATE typst_live SET version = $2, text = $3, updated_at = now() WHERE file_id = $1;

-- name: TypstLiveUpdatesAfter :many
SELECT version, client_id, changes FROM typst_live_updates
WHERE file_id = sqlc.arg(file_id) AND version > sqlc.arg(after) ORDER BY version LIMIT 5000;

-- name: SetTypstLiveBase :exec
UPDATE typst_live SET base_text = $2, base_etag = $3, written_at = now() WHERE file_id = $1;

-- name: EndTypstLive :exec
DELETE FROM typst_live WHERE file_id = $1 AND epoch = $2 AND version = $3;
