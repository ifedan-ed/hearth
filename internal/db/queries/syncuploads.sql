-- Upload sessions of the sync API (docs/sync-api.md section 10;
-- internal/files sessions.go is the only caller). Every change of a
-- session's state runs in a transaction that first locks its row
-- (LockSyncUpload), so a chunk, a finish's claim, its gate and an abort
-- happen one after the other.

-- leased: a finish holds the session at this moment, by the database's
-- clock (the one every lease is timed by). clock_timestamp(), never now():
-- now() is the transaction's start, stale in a statement that waited for
-- a row lock.
-- name: LockSyncUpload :one
SELECT sqlc.embed(sync_uploads), coalesce(lease_until > clock_timestamp(), false)::boolean AS leased
FROM sync_uploads WHERE user_id = $1 AND upload_id = $2 FOR UPDATE;

-- name: GetSyncUpload :one
SELECT sqlc.embed(sync_uploads), coalesce(lease_until > clock_timestamp(), false)::boolean AS leased
FROM sync_uploads WHERE user_id = $1 AND upload_id = $2;

-- name: SyncUploadByID :one
SELECT * FROM sync_uploads WHERE id = $1;

-- A session of either kind: chunk_size for section 10's, sources (and a
-- plan, AddSyncUploadPlan in the same transaction) for a block upload's.
-- name: AddSyncUpload :one
INSERT INTO sync_uploads (user_id, upload_id, kind, parent_id, name, file_id, size, hash, chunk_size, sources, mtime, exec, if_match, if_hash, active_at, epochs)
VALUES ($1, $2, sqlc.arg(kind)::text, sqlc.narg(parent_id)::bigint, sqlc.narg(name)::text, sqlc.narg(file_id)::bigint, $3, $4,
        sqlc.narg(chunk_size)::bigint, sqlc.narg(sources)::text[], $5,
        sqlc.narg(exec)::boolean, sqlc.narg(if_match)::text, sqlc.narg(if_hash)::bytea, $6, sqlc.narg(epochs)::text[])
RETURNING *;

-- name: AddSyncUploadPlan :exec
INSERT INTO sync_upload_plans (upload_id, hashes, sizes) VALUES ($1, $2, $3);

-- name: SyncUploadPlan :one
SELECT * FROM sync_upload_plans WHERE upload_id = $1;

-- One chunk of a block upload's plan, by its index (from 0), without
-- reading the rest: a chunk's request needs only its own size and hash.
-- n is how many chunks the plan has.
-- name: SyncUploadPlanChunk :one
SELECT substring(hashes FROM sqlc.arg(i)::int * 32 + 1 FOR 32)::bytea AS hash,
       get_byte(sizes, sqlc.arg(i)::int * 4) * 16777216 + get_byte(sizes, sqlc.arg(i)::int * 4 + 1) * 65536
         + get_byte(sizes, sqlc.arg(i)::int * 4 + 2) * 256 + get_byte(sizes, sqlc.arg(i)::int * 4 + 3) AS size,
       length(sizes) / 4 AS n
FROM sync_upload_plans WHERE upload_id = $1 AND sqlc.arg(i)::int >= 0 AND sqlc.arg(i)::int < length(sizes) / 4;

-- name: TouchSyncUpload :exec
UPDATE sync_uploads SET active_at = greatest(active_at, sqlc.arg(at)::timestamptz) WHERE id = $1;

-- name: DeleteSyncUpload :exec
DELETE FROM sync_uploads WHERE id = $1;

-- A finish takes an open session. Leases are timed by the database's
-- clock alone (every instance judges them by the same time): a lease runs
-- for lease_secs from now().
-- name: ClaimSyncUpload :execrows
UPDATE sync_uploads SET state = 'finishing', lease = sqlc.arg(lease)::text,
       lease_until = clock_timestamp() + make_interval(secs => sqlc.arg(lease_secs)::double precision),
       active_at = greatest(active_at, sqlc.arg(at)::timestamptz)
WHERE id = $1 AND state = 'open';

-- The joiner keeps its lease while it works. A lease that ran out is dead
-- and is not renewed: no row then (also when the session was aborted,
-- reopened or finished).
-- name: RenewSyncUpload :execrows
UPDATE sync_uploads SET lease_until = clock_timestamp() + make_interval(secs => sqlc.arg(lease_secs)::double precision)
WHERE id = $1 AND lease = sqlc.arg(lease)::text AND state IN ('finishing', 'committing') AND lease_until > clock_timestamp();

-- The gate: in the transaction that commits the write's intent, so the
-- session is committing exactly when an intent (or its record) exists.
-- A lease that ran out does not pass: its session may already have been
-- opened again by another instance.
-- name: GateSyncUpload :execrows
UPDATE sync_uploads SET state = 'committing'
WHERE id = $1 AND lease = sqlc.arg(lease)::text AND state = 'finishing' AND lease_until > clock_timestamp();

-- A finish that did not make the file gives the session back: unless
-- its write's intent is still there (the write stopped after it began to
-- show, and recovery will record it, finishing the session).
-- name: ReleaseSyncUpload :execrows
UPDATE sync_uploads u SET state = 'open', lease = NULL, lease_until = NULL
WHERE u.id = $1 AND u.lease = sqlc.arg(lease)::text AND u.state IN ('finishing', 'committing')
  AND NOT EXISTS (SELECT 1 FROM fs_intents i WHERE i.kind = 'write' AND (i.body->>'session')::bigint = u.id);

-- A lease that ran out with no operation behind it any more: never while
-- the session's write has an intent (that intent makes the file and
-- finishes the session). Run only after LockSyncUpload in the same
-- transaction: this statement's snapshot then begins after the lock is
-- held, so it sees the intent of a gate that committed while it waited
-- (an UPDATE that itself waited for the row would read fs_intents as of
-- before that commit).
-- name: ReopenSyncUpload :execrows
UPDATE sync_uploads u SET state = 'open', lease = NULL, lease_until = NULL
WHERE u.id = $1 AND u.state IN ('finishing', 'committing') AND u.lease_until <= clock_timestamp()
  AND NOT EXISTS (SELECT 1 FROM fs_intents i WHERE i.kind = 'write' AND (i.body->>'session')::bigint = u.id);

-- Recorded in the write's own recording transaction (or, for a write that
-- changed nothing, under its hold): the file and the answer.
-- name: FinishSyncUpload :exec
UPDATE sync_uploads SET state = 'finished', lease = NULL, lease_until = NULL, created = sqlc.arg(created)::boolean,
       result = sqlc.arg(result)::jsonb, finished_at = sqlc.arg(at)::timestamptz, active_at = greatest(active_at, sqlc.arg(at)::timestamptz)
WHERE id = $1;

-- name: JoinedSyncUpload :exec
UPDATE sync_uploads SET joined_set = sqlc.arg(joined_set)::text, joined_hash = sqlc.arg(joined_hash)::bytea WHERE id = $1;

-- name: SyncUploadChunks :many
SELECT * FROM sync_upload_chunks WHERE upload_id = $1 ORDER BY n;

-- name: GetSyncUploadChunk :one
SELECT * FROM sync_upload_chunks WHERE upload_id = $1 AND n = $2;

-- A block upload's chunk by its hash: one stored chunk serves every place
-- its manifest names that hash (docs/sync-api.md 21.7).
-- name: SyncUploadChunkByHash :one
SELECT * FROM sync_upload_chunks WHERE upload_id = $1 AND hash = $2 ORDER BY n LIMIT 1;

-- A finished session's chunks are no longer needed: their rows go (the
-- caller unstages their bytes).
-- name: DropSyncUploadChunks :many
DELETE FROM sync_upload_chunks WHERE upload_id = $1 RETURNING staged;

-- A chunk whose bytes were found gone: its row goes, if it still names
-- those bytes, so that the session asks for the chunk again.
-- name: DropLostSyncUploadChunk :execrows
DELETE FROM sync_upload_chunks WHERE upload_id = $1 AND n = $2 AND staged = $3;

-- name: PutSyncUploadChunk :exec
INSERT INTO sync_upload_chunks (upload_id, n, size, hash, staged) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (upload_id, n) DO UPDATE SET size = excluded.size, hash = excluded.hash, staged = excluded.staged;

-- Every chunk's staged name: the staged-bytes sweep spares them.
-- name: AllSyncUploadStaged :many
SELECT staged FROM sync_upload_chunks;

-- Sessions past their time to live (as of `now`): unfinished ones by
-- their last activity, finished ones by their finish.
-- name: ExpiredSyncUploads :many
SELECT sqlc.embed(sync_uploads), coalesce(lease_until > clock_timestamp(), false)::boolean AS leased
FROM sync_uploads
WHERE (state <> 'finished' AND active_at < sqlc.arg(before)::timestamptz)
   OR (state = 'finished' AND finished_at < sqlc.arg(before)::timestamptz)
ORDER BY id
LIMIT 500;

-- The intents of writes a session's finish committed (writeOp.Session).
-- name: SyncUploadIntents :many
SELECT * FROM fs_intents WHERE kind = 'write' AND (body->>'session')::bigint = sqlc.arg(session)::bigint ORDER BY id;

-- The hash check (docs/sync-api.md section 12): for each hash, one file of
-- the storage at or below root_path, outside the nested subtrees, that has
-- it now. The trash and versions are other rows (their own storage keys,
-- file_versions) and never answer.
-- name: HaveHashes :many
SELECT DISTINCT ON (e.content_hash) e.id, e.size, e.content_hash
FROM fs_entries e
WHERE e.storage_key = sqlc.arg(storage_key)::text
  AND e.content_hash = ANY(sqlc.arg(hashes)::bytea[])
  AND NOT e.is_dir
  AND (sqlc.arg(root_path)::text = '' OR e.path = sqlc.arg(root_path)::text
       OR left(e.path, length(sqlc.arg(root_path)::text) + 1) = sqlc.arg(root_path)::text || '/')
  AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg(nested)::text[]) AS x(p) WHERE left(e.path, length(x.p) + 1) = x.p || '/')
ORDER BY e.content_hash, e.id;
