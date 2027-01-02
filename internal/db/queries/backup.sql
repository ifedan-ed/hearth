-- Backups (internal/backup): the server's settings and runs, and personal
-- backups.

-- name: BackupSettings :one
SELECT * FROM backup_settings WHERE id;

-- name: EnsureBackupSettings :exec
-- The one row, made if a restore of an older database or an emptied test
-- database lacks it.
INSERT INTO backup_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: BackupPlaces :many
SELECT * FROM backup_places ORDER BY id;

-- name: CreateBackupPlace :exec
INSERT INTO backup_places (name, kind, params, secret_sealed) VALUES ($1, $2, $3, $4);

-- name: UpdateBackupPlace :exec
-- Another address holds none of the backups made so far.
UPDATE backup_places SET name = sqlc.arg(name), kind = sqlc.arg(kind), params = sqlc.arg(params), secret_sealed = sqlc.arg(secret_sealed),
    last_ok_at = CASE WHEN kind = sqlc.arg(kind) AND params = sqlc.arg(params) THEN last_ok_at END
WHERE id = sqlc.arg(id);

-- name: DeleteBackupPlace :execrows
DELETE FROM backup_places WHERE id = $1;

-- name: BackupPlaceSaved :exec
-- Only while it is the address the backup went to.
UPDATE backup_places SET last_ok_at = now() WHERE id = $1 AND kind = $2 AND params = $3;

-- name: BackupPlacePruned :exec
UPDATE backup_places SET last_prune_at = now() WHERE id = $1;

-- name: BackupPlaceTested :exec
UPDATE backup_places SET last_test_at = now() WHERE id = $1;

-- name: BackupPlaceToTest :one
-- Of the places that hold a backup, the one tested longest ago.
SELECT id FROM backup_places WHERE last_ok_at IS NOT NULL ORDER BY last_test_at NULLS FIRST, id LIMIT 1;

-- name: SetBackupSchedule :one
UPDATE backup_settings SET schedule_on = $1, hour = $2, minute = $3, keep_daily = $4, keep_weekly = $5, keep_monthly = $6,
    keep_yearly = $7, test_on = $8, test_weekday = $9, test_hour = $10, key_recipient = $11, upload_kib = $12,
    personal_hours = $13, personal_kib = $14, updated_at = now()
WHERE id RETURNING *;

-- name: SetMailBackup :exec
UPDATE backup_settings SET mail_on = $1, mail_apart = $2, mail_hour = $3, mail_minute = $4, updated_at = now() WHERE id;

-- name: StartBackupRun :one
INSERT INTO backup_runs (kind, by_user, run_ref) VALUES ($1, $2, $3) RETURNING *;

-- name: FinishBackupRun :exec
UPDATE backup_runs SET state = sqlc.arg(state), finished_at = now(), report = sqlc.arg(report), error = sqlc.arg(error),
    run_ref = CASE WHEN sqlc.arg(run_ref)::text = '' THEN run_ref ELSE sqlc.arg(run_ref)::text END
WHERE id = sqlc.arg(id);

-- name: BackupRuns :many
SELECT * FROM backup_runs WHERE kind = ANY(sqlc.arg(kinds)::text[]) ORDER BY started_at DESC, id DESC LIMIT sqlc.arg(lim);

-- name: BackupRunsRunning :many
SELECT * FROM backup_runs WHERE state = 'running' ORDER BY started_at;

-- name: FailStaleBackupRuns :exec
-- Runs left "running" by a server that stopped (the job runs again).
UPDATE backup_runs SET state = 'failed', finished_at = now(), error = 'stopped with the server'
WHERE state = 'running' AND started_at < sqlc.arg(before);

-- name: BackupHomes :many
-- Every account with its home, for a backup's manifest (who was who when
-- the files were copied).
SELECT id, username::text AS username, display_name FROM users WHERE kind <> 'remote' ORDER BY id;

-- The folders teamfolders/<id> of the file store: libraries kept on a
-- team folder's storage ("tf:<id>"), named by their space.
-- name: BackupTeamFolders :many
SELECT substr(l.storage_key, 4)::bigint AS id, s.title AS name
FROM space_libraries l JOIN spaces s ON s.id = l.space_id
WHERE l.storage_key LIKE 'tf:%' ORDER BY 1;

-- name: BackupEndToEndFolders :many
-- Folders encrypted end to end, by storage and path: a restore of one
-- person or folder leaves them out (their names and contents are sealed by
-- the people's keys).
SELECT e.storage_key, e.path FROM crypt_folders c JOIN fs_entries e ON e.id = c.entry_id WHERE c.mode = 'e2ee' ORDER BY 1, 2;

-- ------------------------------------------------------------ personal --

-- name: PersonalBackups :many
SELECT * FROM personal_backups WHERE user_id = $1 ORDER BY id;

-- name: PersonalBackup :one
SELECT * FROM personal_backups WHERE id = $1;

-- name: PersonalBackupForUpdate :one
-- The backup, held against other changes until the transaction ends.
SELECT * FROM personal_backups WHERE id = $1 FOR UPDATE;

-- name: CreatePersonalBackup :one
INSERT INTO personal_backups (user_id, name, kind, params, folders, age_recipient, mirror, enabled)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *;

-- name: UpdatePersonalBackup :one
UPDATE personal_backups SET name = $3, params = $4, folders = $5, age_recipient = $6, mirror = $7, enabled = $8
WHERE id = $1 AND user_id = $2 RETURNING *;

-- name: SetPersonalBackupSecret :exec
UPDATE personal_backups SET secret_sealed = $2 WHERE id = $1;

-- name: DeletePersonalBackup :execrows
DELETE FROM personal_backups WHERE id = $1 AND user_id = $2;

-- name: PersonalBackupsDue :many
-- Backups switched on whose last start is older than the cutoff (or that
-- never ran), with their owner still enabled.
SELECT b.id FROM personal_backups b JOIN users u ON u.id = b.user_id
WHERE b.enabled AND u.disabled_at IS NULL AND (b.last_started IS NULL OR b.last_started < sqlc.arg(before))
ORDER BY b.last_started NULLS FIRST, b.id;

-- name: StartPersonalBackup :exec
UPDATE personal_backups SET last_started = now() WHERE id = $1;

-- name: FinishPersonalBackup :one
UPDATE personal_backups SET last_finished = now(), last_report = sqlc.arg(report), last_error = sqlc.arg(error),
    last_ok = CASE WHEN sqlc.arg(error)::text = '' THEN now() ELSE last_ok END,
    failures = CASE WHEN sqlc.arg(error)::text = '' THEN 0 ELSE failures + 1 END
WHERE id = sqlc.arg(id) RETURNING failures;

-- name: PersonalBackupFiles :many
SELECT entry_id, path, etag, size FROM personal_backup_files WHERE backup_id = $1;

-- name: PutPersonalBackupFile :execrows
-- Records a copy only while the backup is as the run read it: every save
-- of a backup seals its secrets anew, so they say so. The row is held
-- until the record is in, so a save that forgets the files forgets it too.
INSERT INTO personal_backup_files (backup_id, entry_id, path, etag, size)
SELECT b.id, sqlc.arg(entry_id)::bigint, sqlc.arg(path)::text, sqlc.arg(etag)::text, sqlc.arg(size)::bigint
FROM personal_backups b WHERE b.id = sqlc.arg(backup_id) AND b.secret_sealed IS NOT DISTINCT FROM sqlc.narg(secret_sealed)::bytea
FOR SHARE OF b
ON CONFLICT (backup_id, entry_id) DO UPDATE SET path = excluded.path, etag = excluded.etag, size = excluded.size;

-- name: DeletePersonalBackupFile :exec
DELETE FROM personal_backup_files WHERE backup_id = $1 AND entry_id = $2;

-- name: ForgetPersonalBackupFiles :exec
-- A backup whose target or encryption changed starts again from nothing.
DELETE FROM personal_backup_files WHERE backup_id = $1;
