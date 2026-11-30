-- Archives in Files (internal/archives).

-- name: ArchiveSettings :one
SELECT max_bytes, max_files, max_ratio FROM archive_settings WHERE id;

-- The row the migration wrote, put back if it is missing (a database
-- emptied by the tests).
-- name: EnsureArchiveSettings :exec
INSERT INTO archive_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: SetArchiveSettings :exec
INSERT INTO archive_settings (max_bytes, max_files, max_ratio) VALUES ($1, $2, $3)
ON CONFLICT (id) DO UPDATE SET max_bytes = EXCLUDED.max_bytes, max_files = EXCLUDED.max_files,
    max_ratio = EXCLUDED.max_ratio, updated_at = now();

-- A new job, unless the person already has @most_open ones queued or
-- running (none then: no row).
-- name: CreateArchiveJob :one
INSERT INTO archive_jobs (user_id, kind, name, total)
SELECT @user_id, @kind, @name, @total
WHERE (SELECT count(*) FROM archive_jobs
       WHERE user_id = @user_id AND state IN ('queued', 'running', 'cancelling')) < @most_open::int
RETURNING *;

-- name: ArchiveJob :one
SELECT * FROM archive_jobs WHERE id = $1;

-- A person's jobs, newest first.
-- name: ArchiveJobsOf :many
SELECT * FROM archive_jobs WHERE user_id = $1 ORDER BY id DESC LIMIT $2;

-- The run begins: the row as it was (a run cut short by a restart finds
-- it running already).
-- name: StartArchiveJob :one
UPDATE archive_jobs SET state = CASE WHEN state = 'queued' THEN 'running' ELSE state END
WHERE id = $1 AND state IN ('queued', 'running', 'cancelling')
RETURNING *;

-- Progress; the answer says whether Cancel came meanwhile.
-- name: ArchiveJobProgress :one
UPDATE archive_jobs SET done = $2, total = $3, files = $4 WHERE id = $1 RETURNING state;

-- A top item an extraction made.
-- name: ArchiveJobMade :exec
UPDATE archive_jobs SET made = array_append(made, @made::text) WHERE id = @id;

-- A run started again from nothing (after a restart took the last one).
-- name: ResetArchiveJob :exec
UPDATE archive_jobs SET made = '{}', done = 0, files = 0 WHERE id = $1;

-- name: EndArchiveJob :one
UPDATE archive_jobs SET state = @state, result = @result, code = @code, error = @error, finished_at = now()
WHERE id = @id AND state IN ('queued', 'running', 'cancelling')
RETURNING *;

-- Cancel: a queued job at once, a running one at its next progress.
-- name: CancelArchiveJob :one
UPDATE archive_jobs SET state = CASE WHEN state = 'queued' THEN 'cancelled' ELSE 'cancelling' END,
    finished_at = CASE WHEN state = 'queued' THEN now() END
WHERE id = $1 AND user_id = $2 AND state IN ('queued', 'running', 'cancelling')
RETURNING *;

-- name: SweepArchiveJobs :execrows
DELETE FROM archive_jobs WHERE finished_at < now() - interval '1 day';
