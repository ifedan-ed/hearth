-- The virus scan in the background (internal/files checks.go, holds.go,
-- quarantine.go).

-- name: ScanSettings :one
SELECT * FROM scan_settings WHERE id;

-- The row the migration wrote, put back if it is missing (a database
-- emptied by the tests); its values are the table's defaults, as there.
-- name: EnsureScanSettings :exec
INSERT INTO scan_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: SetScanSettings :exec
INSERT INTO scan_settings (mode, max_bytes) VALUES ($1, $2)
ON CONFLICT (id) DO UPDATE SET mode = EXCLUDED.mode, max_bytes = EXCLUDED.max_bytes, updated_at = now();

-- name: Verdict :one
SELECT * FROM scan_verdicts WHERE sha256 = $1;

-- A content seen again (a copy, a re-upload): newest first for rescans.
-- name: TouchVerdict :exec
UPDATE scan_verdicts SET last_seen = now() WHERE sha256 = $1;

-- name: PutVerdict :exec
INSERT INTO scan_verdicts (sha256, size, infected, signature, limits_hit, db_version, scanned_at, last_seen)
VALUES ($1, $2, $3, $4, $5, $6, now(), now())
ON CONFLICT (sha256) DO UPDATE SET size = EXCLUDED.size, infected = EXCLUDED.infected, signature = EXCLUDED.signature,
    limits_hit = EXCLUDED.limits_hit, db_version = EXCLUDED.db_version, scanned_at = now(), last_seen = now();

-- name: VerdictCount :one
SELECT count(*) FROM scan_verdicts;

-- A new content to check: a new generation, at the back of the queue.
-- name: SetPending :one
INSERT INTO file_scans (file_id, version_id, state, size, sha256)
VALUES ($1, 0, 'pending', $2, $3)
ON CONFLICT (file_id, version_id) DO UPDATE SET state = 'pending', gen = nextval('file_scans_gen'),
    size = EXCLUDED.size, sha256 = EXCLUDED.sha256, queued_at = now(),
    attempts = 0, claimed_until = NULL, checked_at = NULL
RETURNING gen;

-- A content settled at once (media, or a verdict already known).
-- name: SetChecked :exec
INSERT INTO file_scans (file_id, version_id, state, size, sha256, checked_at)
VALUES ($1, 0, 'done', $2, $3, now())
ON CONFLICT (file_id, version_id) DO UPDATE SET state = 'done', gen = nextval('file_scans_gen'),
    size = EXCLUDED.size, sha256 = EXCLUDED.sha256, attempts = 0,
    claimed_until = NULL, checked_at = now();

-- The current content's row goes with it when it becomes a version.
-- name: ScanToVersion :exec
UPDATE file_scans SET version_id = sqlc.arg(version_id)::bigint WHERE file_id = $1 AND version_id = 0;

-- name: DropScan :exec
DELETE FROM file_scans WHERE file_id = $1 AND version_id = $2;

-- The contents of one file still waiting for their check (its current
-- content and any old version replaced before its check).
-- name: PendingScansOf :many
SELECT * FROM file_scans WHERE file_id = $1 AND state = 'pending' ORDER BY version_id;

-- Every file waiting for a check, with its size: what the sweep and the
-- scanner's return put back on the job lanes.
-- name: PendingScans :many
SELECT file_id, max(size)::bigint AS size FROM file_scans WHERE state = 'pending' GROUP BY file_id ORDER BY min(queued_at) LIMIT $1;

-- A check under way (Administration shows it as being checked).
-- name: MarkChecking :exec
UPDATE file_scans SET claimed_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int), attempts = attempts + 1
WHERE file_id = $1 AND version_id = $2 AND gen = $3;

-- A check finished: only if no newer content came meanwhile.
-- name: FinishScan :execrows
UPDATE file_scans SET state = 'done', sha256 = $4, claimed_until = NULL, checked_at = now()
WHERE file_id = $1 AND version_id = $2 AND gen = $3;

-- No verdict (the scanner away): the job is retried by the scheduler.
-- name: UnmarkChecking :exec
UPDATE file_scans SET claimed_until = NULL WHERE file_id = $1 AND version_id = $2 AND gen = $3;

-- name: ScanQueue :one
SELECT count(*) FILTER (WHERE claimed_until IS NULL OR claimed_until < now()) AS waiting,
       count(*) FILTER (WHERE claimed_until >= now()) AS checking
FROM file_scans WHERE state = 'pending';

-- Scanning turned off: nothing is held for a check any more.
-- name: ReleasePending :many
DELETE FROM file_scans WHERE state = 'pending' RETURNING file_id, version_id;

-- Files whose content this is (a detection by newer signatures).
-- name: ScansWithSha :many
SELECT * FROM file_scans WHERE sha256 = $1 AND state = 'done';

-- Contents to check again under a newer signature database (seen since
-- seen_since, or with a verdict older than scanned_before), contents of
-- shared files first, then the newest.
-- name: RescanDue :many
SELECT v.sha256 FROM scan_verdicts v
WHERE NOT v.infected AND v.db_version < sqlc.arg(db_version)::int
  AND (v.last_seen >= sqlc.arg(seen_since)::timestamptz OR v.scanned_at < sqlc.arg(scanned_before)::timestamptz)
ORDER BY EXISTS (SELECT 1 FROM file_scans f JOIN shares s ON s.file_id = f.file_id WHERE f.sha256 = v.sha256) DESC,
         v.last_seen DESC
LIMIT sqlc.arg(lim);

-- name: RescanBacklog :one
SELECT count(*) FROM scan_verdicts WHERE NOT infected AND db_version < $1;

-- name: ForgetVerdict :exec
DELETE FROM scan_verdicts WHERE sha256 = $1;

-- Checked contents inside a folder (or the file itself), by path below
-- it: what a copy carries to its new files.
-- name: ScansUnder :many
SELECT substr(e.path, length(sqlc.arg(path)::text) + 1)::text AS rel, s.size, s.sha256 FROM file_scans s JOIN fs_entries e ON e.id = s.file_id
WHERE e.storage_key = sqlc.arg(storage_key)::text AND s.version_id = 0 AND s.state = 'done' AND s.sha256 IS NOT NULL
  AND (e.path = sqlc.arg(path)::text OR starts_with(e.path, sqlc.arg(path)::text || '/'));

-- name: PutScansAt :exec
INSERT INTO file_scans (file_id, version_id, state, size, sha256, checked_at)
SELECT e.id, 0, 'done', x.size, x.sha, now()
FROM unnest(sqlc.arg(paths)::text[]) WITH ORDINALITY AS p(path, n)
JOIN unnest(sqlc.arg(sizes)::bigint[]) WITH ORDINALITY AS z(size, n) USING (n)
JOIN unnest(sqlc.arg(shas)::bytea[]) WITH ORDINALITY AS h(sha, n) USING (n)
CROSS JOIN LATERAL (SELECT p.path, z.size, h.sha) AS x
JOIN fs_entries e ON e.storage_key = sqlc.arg(storage_key)::text AND e.path = x.path
ON CONFLICT (file_id, version_id) DO UPDATE SET state = 'done', gen = nextval('file_scans_gen'), size = EXCLUDED.size,
    sha256 = EXCLUDED.sha256, claimed_until = NULL, checked_at = now();


-- name: AddFinding :one
INSERT INTO scan_findings (file_id, version_id, sha256, signature, db_version, found_by)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (file_id, version_id, signature) WHERE dismissed_at IS NULL DO NOTHING
RETURNING *;

-- The open findings on these files' current contents (the mark).
-- name: FindingsOf :many
SELECT DISTINCT ON (file_id) file_id, id, signature FROM scan_findings
WHERE file_id = ANY(sqlc.arg(ids)::bigint[]) AND version_id = 0 AND dismissed_at IS NULL
ORDER BY file_id, found_at DESC;

-- name: FindingByID :one
SELECT * FROM scan_findings WHERE id = $1;

-- Open findings, newest first, with where the file is and whose it is;
-- not those of files in the trash (they come back with a restore).
-- name: ListFindings :many
SELECT f.*, e.storage_key, e.path, e.name, e.size
FROM scan_findings f JOIN fs_entries e ON e.id = f.file_id
WHERE f.dismissed_at IS NULL AND e.storage_key NOT LIKE 'trash:%'
ORDER BY f.found_at DESC LIMIT 500;

-- An admin judged a finding a false alarm.
-- name: DismissFinding :execrows
UPDATE scan_findings SET dismissed_at = now(), dismissed_by = $2 WHERE id = $1 AND dismissed_at IS NULL;

-- ...and its content's verdict remembers it for that signature.
-- name: DismissVerdict :exec
UPDATE scan_verdicts SET dismissed_signature = $2 WHERE sha256 = $1;

-- Trash items whose file carries an open finding (the trash's mark).
-- name: TrashFindings :many
SELECT DISTINCT e.storage_key FROM scan_findings f JOIN fs_entries e ON e.id = f.file_id
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]) AND e.path = '' AND f.version_id = 0 AND f.dismissed_at IS NULL;

-- A file written over: its findings now concern the version kept.
-- name: FindingsToVersion :exec
UPDATE scan_findings SET version_id = sqlc.arg(version_id)::bigint WHERE file_id = $1 AND version_id = 0;
