-- Uploads from a link (internal/linkupload; migration 00117).

-- name: LockLinkUploadsOf :exec
-- Held for the transaction that counts and adds one person's uploads, so
-- two starts at once cannot both pass the per-person limit.
SELECT pg_advisory_xact_lock(7340301, sqlc.arg(user_id)::int);

-- name: CountUnfinishedLinkUploads :one
SELECT count(*) FROM link_uploads
WHERE user_id = $1 AND state IN ('queued', 'running', 'cancelling');

-- name: CreateLinkUpload :one
INSERT INTO link_uploads (user_id, url, folder_id) VALUES ($1, $2, $3)
RETURNING *;

-- name: GetLinkUpload :one
SELECT * FROM link_uploads WHERE id = $1 AND user_id = $2;

-- name: LinkUploadByID :one
SELECT * FROM link_uploads WHERE id = $1;

-- name: ListLinkUploads :many
-- A person's uploads, newest first (the transfers panel after a reload or
-- a reconnect).
SELECT * FROM link_uploads WHERE user_id = $1 ORDER BY id DESC LIMIT $2;

-- name: StartLinkUpload :one
-- The job takes its upload: queued becomes running; a cancelled one's
-- state is answered as it is, so the job ends it.
UPDATE link_uploads SET state = CASE WHEN state = 'queued' THEN 'running' ELSE state END
WHERE id = $1 AND state IN ('queued', 'running', 'cancelling')
RETURNING state;

-- name: LinkUploadProgress :one
-- The job's progress, once a second at most; the answer is the state, so
-- a Cancel made in another process reaches the job here.
UPDATE link_uploads SET received = $2, total = $3, name = $4
WHERE id = $1
RETURNING state;

-- name: EndLinkUpload :one
UPDATE link_uploads SET state = $2, error = $3, file_id = $4, name = $5, received = $6, finished_at = now()
WHERE id = $1 AND state IN ('queued', 'running', 'cancelling')
RETURNING *;

-- name: CancelLinkUpload :one
-- Cancel: a queued upload is cancelled at once, a running one asks its
-- job to stop (cancelling) and the job ends it.
UPDATE link_uploads SET state = CASE WHEN state = 'queued' THEN 'cancelled' ELSE 'cancelling' END,
    finished_at = CASE WHEN state = 'queued' THEN now() ELSE finished_at END
WHERE id = $1 AND user_id = $2 AND state IN ('queued', 'running')
RETURNING state;

-- name: EndLostLinkUploads :exec
-- Uploads whose job is over though their end was never written (the
-- database failed at that moment): failed a day later, so they stop
-- counting against the person's limit.
UPDATE link_uploads l SET state = 'failed', error = 'The download stopped; try again', finished_at = now()
WHERE l.state IN ('queued', 'running', 'cancelling') AND l.created_at < now() - interval '1 day'
    AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.kind = sqlc.arg(kind) AND j.key = l.id::text AND j.state IN ('pending', 'running'));

-- name: SweepLinkUploads :execrows
DELETE FROM link_uploads WHERE created_at < now() - interval '7 days'
    AND state IN ('cancelled', 'done', 'failed');

-- name: GetLinkUploadSettings :one
SELECT * FROM link_upload_settings WHERE id;

-- name: SetLinkUploadSettings :exec
INSERT INTO link_upload_settings (max_bytes) VALUES ($1)
ON CONFLICT (id) DO UPDATE SET max_bytes = EXCLUDED.max_bytes, updated_at = now();

-- name: GetUploadFolder :one
SELECT folder_id FROM user_upload_folder WHERE user_id = $1;

-- name: SetUploadFolder :exec
INSERT INTO user_upload_folder (user_id, folder_id) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET folder_id = EXCLUDED.folder_id, updated_at = now();

-- name: ListUnfinishedLinkUploads :many
-- A person's downloads still waiting or running, oldest first: what Files'
-- transfers panel shows when it opens (folded into its first listing).
-- The person's rows through link_uploads_user (a week's at most), the
-- state filtered on them.
SELECT * FROM link_uploads WHERE user_id = $1 AND state IN ('queued', 'running', 'cancelling')
ORDER BY id;
