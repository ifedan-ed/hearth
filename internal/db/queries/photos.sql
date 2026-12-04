-- Photos (internal/photos): the index over files, the timeline, the
-- pipeline's state. See migration 00037 for what each table is for.

-- ------------------------------------------------------------- library --

-- name: EnsurePhotoLibrary :one
INSERT INTO photo_libraries (user_id) VALUES ($1)
ON CONFLICT (user_id) DO UPDATE SET user_id = EXCLUDED.user_id
RETURNING *;

-- name: PhotoLibrary :one
SELECT * FROM photo_libraries WHERE user_id = $1;

-- name: PhotoLibraryVersion :one
SELECT version FROM photo_libraries WHERE user_id = $1;

-- Whether a person uses Photos: a library already, or a folder called
-- Photos at the top of their own files.
-- name: UsesPhotos :one
SELECT EXISTS (SELECT 1 FROM photo_libraries WHERE user_id = sqlc.arg(user_id)::bigint
    UNION ALL SELECT 1 FROM fs_entries WHERE storage_key = sqlc.arg(home)::text AND path = 'Photos' AND is_dir);

-- ------------------------------------------------------------- sources --

-- name: PhotoSources :many
SELECT * FROM photo_sources WHERE user_id = $1 ORDER BY kind DESC, path;

-- name: PhotoSource :one
SELECT * FROM photo_sources WHERE id = $1 AND user_id = $2;

-- name: AddPhotoSource :one
INSERT INTO photo_sources (user_id, path, kind, storage_key, root) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id, path) DO UPDATE SET storage_key = EXCLUDED.storage_key, root = EXCLUDED.root, state = 'ok'
RETURNING *;

-- name: DeletePhotoSource :execrows
DELETE FROM photo_sources WHERE id = $1 AND user_id = $2 AND kind = 'folder';

-- name: SetPhotoSourcePlace :exec
UPDATE photo_sources SET storage_key = $2, root = $3, state = $4 WHERE id = $1;

-- A scan that read its storage: the source is answering again.
-- name: MarkPhotoSourceScanned :exec
UPDATE photo_sources SET scanned_at = now(), state = CASE WHEN state = 'offline' THEN 'ok' ELSE state END WHERE id = $1;

-- A scan whose storage did not answer.
-- name: MarkPhotoSourceOffline :exec
UPDATE photo_sources SET state = 'offline' WHERE id = $1 AND state = 'ok';

-- ---------------------------------------------------------------- mounts --

-- The external and network mounts a person shows in their timeline.
-- name: PhotoMountsIncluded :many
SELECT storage_key FROM photo_mounts WHERE user_id = $1;

-- name: IncludePhotoMount :exec
INSERT INTO photo_mounts (user_id, storage_key) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: ExcludePhotoMount :exec
DELETE FROM photo_mounts WHERE user_id = $1 AND storage_key = $2;

-- A mount left out again: its sources go, and their items with them.
-- name: DeletePhotoSourcesIn :execrows
DELETE FROM photo_sources WHERE user_id = $1 AND storage_key = $2 AND kind = 'folder';

-- --------------------------------------------------------------- catch-up --

-- The storages the catch-up follows: those some source shows.
-- name: PhotoCatchupStorages :many
SELECT DISTINCT s.storage_key, coalesce(c.seq, 0)::bigint AS seq FROM photo_sources s
LEFT JOIN photo_catchup c ON c.storage_key = s.storage_key
WHERE s.state <> 'missing';

-- Media files of a storage changed after a change number, in order: the
-- catch-up's next step (fs_entries_feed). Those whose asset is current
-- are skipped by the sync they get.
-- name: PhotoCatchupChanged :many
SELECT id, change_seq FROM fs_entries
WHERE storage_key = $1 AND change_seq > $2 AND NOT is_dir AND mime = ANY(sqlc.arg(mimes)::text[])
ORDER BY change_seq LIMIT sqlc.arg(max)::int;

-- Of those, the ones the index does not have as they are now: no asset
-- of this version, and no meta stage waiting (a write through Hearth
-- placed it already and queued it).
-- name: PhotoCatchupStale :many
SELECT e.id FROM fs_entries e
WHERE e.id = ANY(sqlc.arg(ids)::bigint[])
  AND NOT EXISTS (SELECT 1 FROM photo_assets a WHERE a.file_id = e.id AND a.etag = e.etag)
  AND NOT EXISTS (SELECT 1 FROM photo_stages st WHERE st.file_id = e.id AND st.stage = 'meta' AND st.state = 'waiting');

-- The newest change number of a storage (where a new storage's catch-up
-- starts: what came before is the first index's).
-- name: PhotoCatchupHead :one
SELECT coalesce(max(change_seq), 0)::bigint FROM fs_entries WHERE storage_key = $1;

-- name: SetPhotoCatchup :exec
INSERT INTO photo_catchup (storage_key, seq) VALUES ($1, $2)
ON CONFLICT (storage_key) DO UPDATE SET seq = greatest(photo_catchup.seq, EXCLUDED.seq);

-- Sources whose storage holds a path: the people a change there concerns.
-- name: PhotoSourcesCovering :many
SELECT * FROM photo_sources
WHERE storage_key = $1 AND state <> 'missing'
  AND (root = '' OR sqlc.arg(path)::text = root OR left(sqlc.arg(path)::text, length(root) + 1) = root || '/'
       OR left(root, length(sqlc.arg(path)::text) + 1) = sqlc.arg(path)::text || '/' OR sqlc.arg(path)::text = '');

-- ---------------------------------------------------------------- index --

-- The media files under a storage path (the path itself when a file).
-- name: MediaUnder :many
SELECT id, storage_key, path, name, mime, etag, size, mtime FROM fs_entries
WHERE storage_key = $1 AND NOT is_dir
  AND (sqlc.arg(path)::text = '' OR path = sqlc.arg(path)::text OR starts_with(path, sqlc.arg(path)::text || '/'))
  AND mime = ANY(sqlc.arg(mimes)::text[]);

-- New assets start with the file's own time (date uncertain) and wait
-- for the meta stage, which reads the real date.
-- name: AddPhotoAssets :many
INSERT INTO photo_assets (file_id, kind, mime, taken_at, taken_local)
SELECT e.id, CASE WHEN e.mime LIKE 'video/%' THEN 'video' ELSE 'photo' END, e.mime, e.mtime, e.mtime AT TIME ZONE 'UTC'
FROM fs_entries e WHERE e.id = ANY(sqlc.arg(ids)::bigint[])
ON CONFLICT (file_id) DO NOTHING
RETURNING file_id;

-- Assets whose file changed since they were read (or were never read).
-- name: StalePhotoAssets :many
SELECT a.file_id FROM photo_assets a JOIN fs_entries e ON e.id = a.file_id
WHERE a.file_id = ANY(sqlc.arg(ids)::bigint[]) AND a.etag <> e.etag;

-- Put each file in the timeline of each person whose source holds it,
-- and take it out of everyone else's. The pairs come as two arrays.
-- name: SetPhotoItems :exec
WITH want AS (
    SELECT u AS user_id, f AS file_id, s AS source_id
    FROM unnest(sqlc.arg(users)::bigint[]) WITH ORDINALITY AS a(u, n)
    JOIN unnest(sqlc.arg(files)::bigint[]) WITH ORDINALITY AS b(f, n) USING (n)
    JOIN unnest(sqlc.arg(sources)::bigint[]) WITH ORDINALITY AS c(s, n) USING (n)
), gone AS (
    DELETE FROM photo_items i
    WHERE i.file_id = ANY(sqlc.arg(all_files)::bigint[])
      AND NOT EXISTS (SELECT 1 FROM want w WHERE w.user_id = i.user_id AND w.file_id = i.file_id)
)
INSERT INTO photo_items (user_id, file_id, source_id, taken_local, shape, video)
SELECT w.user_id, w.file_id, w.source_id, a.taken_local, photo_shape(a.width, a.height), a.kind = 'video'
FROM want w JOIN photo_assets a ON a.file_id = w.file_id
ON CONFLICT (user_id, file_id) DO UPDATE SET source_id = EXCLUDED.source_id;

-- name: RemovePhotoItems :exec
DELETE FROM photo_items WHERE file_id = ANY(sqlc.arg(ids)::bigint[]);

-- After items or links change: a child (a Live Photo's video, a RAW) is
-- shown only when its owner does not see its parent.
-- name: RefreshPhotoShown :exec
UPDATE photo_items i SET shown = (a.parent_id IS NULL OR NOT EXISTS (
        SELECT 1 FROM photo_items p WHERE p.user_id = i.user_id AND p.file_id = a.parent_id))
FROM photo_assets a
WHERE a.file_id = i.file_id
  AND (a.file_id = ANY(sqlc.arg(ids)::bigint[]) OR a.parent_id = ANY(sqlc.arg(ids)::bigint[]))
  AND i.shown IS DISTINCT FROM (a.parent_id IS NULL OR NOT EXISTS (
        SELECT 1 FROM photo_items p WHERE p.user_id = i.user_id AND p.file_id = a.parent_id));

-- name: PhotoAsset :one
SELECT * FROM photo_assets WHERE file_id = $1;

-- The meta stage's result.
-- name: SavePhotoMeta :exec
UPDATE photo_assets SET etag = $2, kind = $3, mime = $4, sha256 = $5, sha1 = $6, first_sha256 = coalesce(first_sha256, $5),
    taken_at = $7, taken_local = $8, tz_offset = $9, date_source = $10, width = $11, height = $12, orientation = $13,
    duration_ms = $14, camera_make = $15, camera_model = $16, lens = $17, exif = $18, latitude = $19, longitude = $20,
    altitude = $21, live_id = $22, raw_preview_offset = $23, raw_preview_length = $24, indexed_at = now()
WHERE file_id = $1;

-- What a file's headers say, read when it is written (header.go): its
-- date and size at once, before the meta stage reads the rest. A date an
-- import or a person set (import, manual) stays.
-- name: SavePhotoHeader :exec
INSERT INTO photo_assets (file_id, kind, mime, taken_at, taken_local, tz_offset, date_source, width, height, orientation, duration_ms)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (file_id) DO UPDATE SET kind = EXCLUDED.kind, mime = EXCLUDED.mime, width = EXCLUDED.width, height = EXCLUDED.height,
    orientation = EXCLUDED.orientation, duration_ms = EXCLUDED.duration_ms,
    taken_at = CASE WHEN photo_assets.date_source IN ('import', 'manual') THEN photo_assets.taken_at ELSE EXCLUDED.taken_at END,
    taken_local = CASE WHEN photo_assets.date_source IN ('import', 'manual') THEN photo_assets.taken_local ELSE EXCLUDED.taken_local END,
    tz_offset = CASE WHEN photo_assets.date_source IN ('import', 'manual') THEN photo_assets.tz_offset ELSE EXCLUDED.tz_offset END,
    date_source = CASE WHEN photo_assets.date_source IN ('import', 'manual') THEN photo_assets.date_source ELSE EXCLUDED.date_source END;

-- Copy what the timeline orders by into everyone's items.
-- name: SyncPhotoItems :exec
UPDATE photo_items i SET taken_local = a.taken_local, shape = photo_shape(a.width, a.height), video = a.kind = 'video'
FROM photo_assets a WHERE a.file_id = i.file_id AND a.file_id = $1;

-- name: SetPhotoThumbhash :exec
UPDATE photo_assets SET thumbhash = $2 WHERE file_id = $1;

-- ---------------------------------------------------------------- links --

-- Pair a Live Photo: the video under the still with the same identifier
-- in the same storage.
-- name: LinkLivePhoto :many
UPDATE photo_assets v SET parent_id = s.file_id, role = 'live'
FROM photo_assets s, fs_entries ve, fs_entries se
WHERE v.live_id = sqlc.arg(live_id)::text AND s.live_id = sqlc.arg(live_id)::text AND v.kind = 'video' AND s.kind = 'photo'
  AND ve.id = v.file_id AND se.id = s.file_id AND ve.storage_key = se.storage_key
  AND v.parent_id IS DISTINCT FROM s.file_id
RETURNING v.file_id;

-- Stack a RAW under the JPEG or HEIC of the same shot (same folder, same
-- name before the extension).
-- name: LinkRawPairs :many
UPDATE photo_assets r SET parent_id = j.file_id, role = 'raw'
FROM fs_entries re, fs_entries je, photo_assets j
WHERE re.id = r.file_id AND je.parent_id = re.parent_id AND je.id = j.file_id AND j.file_id <> r.file_id
  AND re.parent_id = sqlc.arg(folder_id)::bigint
  AND r.mime = ANY(sqlc.arg(raw_mimes)::text[]) AND j.mime = ANY(sqlc.arg(still_mimes)::text[])
  AND lower(regexp_replace(re.name, '\.[^.]*$', '')) = lower(regexp_replace(je.name, '\.[^.]*$', ''))
  AND r.parent_id IS DISTINCT FROM j.file_id
RETURNING r.file_id;

-- A file's links: its parent and children (to delete a pair together).
-- name: PhotoFamily :many
SELECT c.file_id FROM photo_assets c WHERE c.parent_id = sqlc.arg(file_id)::bigint
UNION SELECT p.parent_id FROM photo_assets p WHERE p.file_id = sqlc.arg(file_id)::bigint AND p.parent_id IS NOT NULL;

-- --------------------------------------------------------------- stages --

-- name: SetPhotoStages :exec
INSERT INTO photo_stages (file_id, stage, state)
SELECT unnest(sqlc.arg(ids)::bigint[]), sqlc.arg(stage)::text, 'waiting'
ON CONFLICT (file_id, stage) DO UPDATE SET state = 'waiting', error = '', updated_at = now();

-- name: FinishPhotoStage :exec
INSERT INTO photo_stages (file_id, stage, state, tool, attempts, error) VALUES ($1, $2, $3, $4, 1, $5)
ON CONFLICT (file_id, stage) DO UPDATE SET state = EXCLUDED.state, tool = EXCLUDED.tool, error = EXCLUDED.error,
    attempts = photo_stages.attempts + 1, updated_at = now();

-- name: PhotoStage :one
SELECT * FROM photo_stages WHERE file_id = $1 AND stage = $2;

-- Per stage, how a person's library stands (Photos settings' progress).
-- name: PhotoStageCounts :many
SELECT s.stage, s.state, count(*)::bigint AS n FROM photo_stages s
JOIN photo_items i ON i.file_id = s.file_id AND i.user_id = $1
GROUP BY s.stage, s.state;

-- --------------------------------------------------------------- timeline --

-- The spine: every shown asset of a view in order, with what the layout
-- needs (the local day as days since 1970, the shape). One query per
-- kind of view, each matching its partial index exactly so a hundred
-- thousand rows come from an index-only scan.
-- name: PhotoSpineMain :many
SELECT file_id, (taken_local::date - date '1970-01-01')::int AS day, shape FROM photo_items
WHERE user_id = sqlc.arg(user_id)::bigint AND shown AND NOT archived AND NOT hidden
  AND source_id = ANY(sqlc.arg(sources)::bigint[]) AND (video OR NOT sqlc.arg(videos_only)::bool)
ORDER BY taken_local DESC, file_id DESC;

-- name: PhotoSpineMarked :many
SELECT file_id, (taken_local::date - date '1970-01-01')::int AS day, shape FROM photo_items
WHERE user_id = sqlc.arg(user_id)::bigint AND shown AND (archived OR hidden)
  AND source_id = ANY(sqlc.arg(sources)::bigint[]) AND CASE WHEN sqlc.arg(hidden_view)::bool THEN hidden ELSE archived AND NOT hidden END
ORDER BY taken_local DESC, file_id DESC;

-- name: PhotoSpineFavourites :many
SELECT i.file_id, (i.taken_local::date - date '1970-01-01')::int AS day, i.shape FROM photo_items i
JOIN favourites f ON f.user_id = i.user_id AND f.file_id = i.file_id
WHERE i.user_id = sqlc.arg(user_id)::bigint AND i.shown AND NOT i.hidden AND i.source_id = ANY(sqlc.arg(sources)::bigint[])
ORDER BY i.taken_local DESC, i.file_id DESC;

-- name: PhotoPreparedSpine :one
SELECT version, data FROM photo_spines WHERE user_id = $1;

-- name: SavePhotoSpine :exec
INSERT INTO photo_spines (user_id, version, data) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET version = EXCLUDED.version, data = EXCLUDED.data
WHERE photo_spines.version < EXCLUDED.version;

-- A window of the timeline: the assets by id, with what tiles draw. The
-- library's version is checked in the same statement (no rows: the
-- library changed since that version, or min_version 0 skips the check
-- for views not cached by version), so a window is one round trip.
-- name: PhotoWindow :many
SELECT a.file_id, a.thumbhash, a.taken_local, a.kind, a.duration_ms, a.width, a.height, a.sha256, e.etag,
       EXISTS (SELECT 1 FROM favourites f WHERE f.user_id = sqlc.arg(user_id)::bigint AND f.file_id = a.file_id) AS favourite,
       -- The pairs under it: 1 a Live Photo's video, 2 a RAW (one look).
       coalesce((SELECT bit_or(CASE c.role WHEN 'live' THEN 1 ELSE 2 END) FROM photo_assets c WHERE c.parent_id = a.file_id), 0)::int AS pairs,
       i.archived, i.hidden
FROM photo_assets a JOIN fs_entries e ON e.id = a.file_id
JOIN photo_items i ON i.file_id = a.file_id AND i.user_id = sqlc.arg(user_id)::bigint
WHERE a.file_id = ANY(sqlc.arg(ids)::bigint[])
  AND (sqlc.arg(version)::bigint = 0 OR EXISTS (SELECT 1 FROM photo_libraries l WHERE l.user_id = sqlc.arg(user_id)::bigint AND l.version = sqlc.arg(version)::bigint));

-- name: PhotoItem :one
SELECT * FROM photo_items WHERE user_id = $1 AND file_id = $2;

-- name: MarkPhotoItems :execrows
UPDATE photo_items SET
    archived = CASE WHEN sqlc.arg(set_archived)::bool THEN sqlc.arg(archived)::bool ELSE archived END,
    hidden = CASE WHEN sqlc.arg(set_hidden)::bool THEN sqlc.arg(hidden)::bool ELSE hidden END
WHERE user_id = sqlc.arg(user_id)::bigint AND file_id = ANY(sqlc.arg(ids)::bigint[]);

-- The live and raw children of assets (they follow their parent's marks
-- and deletion).
-- name: PhotoChildren :many
SELECT file_id FROM photo_assets WHERE parent_id = ANY(sqlc.arg(ids)::bigint[]);

-- Which of these files the person has in their timeline (any view).
-- name: PhotoItemsOf :many
SELECT file_id FROM photo_items WHERE user_id = $1 AND file_id = ANY(sqlc.arg(ids)::bigint[]);

-- ---------------------------------------------------------------- trash --

-- The assets of files in a person's trash items (the top entry of each).
-- name: PhotoTrashAssets :many
SELECT t.id AS trash_id, a.file_id, a.thumbhash, a.kind, a.width, a.height, a.sha256, e.etag, a.duration_ms
FROM trash_items t
JOIN fs_entries e ON e.storage_key = 'trash:' || t.id::text AND e.path = ''
JOIN photo_assets a ON a.file_id = e.id
WHERE t.id = ANY(sqlc.arg(ids)::bigint[]);

-- --------------------------------------------------------------- imports --

-- What an import says of a file, laid over what the file says
-- (photo_import_assets, internal/photoimport): its date with its zone
-- (unless the person corrected the date in Hearth), its place where it
-- has one, its description and rating. Run after the meta stage and by
-- the importer, so either order ends the same.
-- name: ApplyPhotoImport :many
UPDATE photo_assets a SET
    taken_at = CASE WHEN f.taken_at IS NOT NULL AND a.date_source <> 'manual' THEN f.taken_at ELSE a.taken_at END,
    taken_local = CASE WHEN f.taken_at IS NOT NULL AND a.date_source <> 'manual' THEN f.taken_local ELSE a.taken_local END,
    tz_offset = CASE WHEN f.taken_at IS NOT NULL AND a.date_source <> 'manual' THEN f.tz_offset ELSE a.tz_offset END,
    date_source = CASE WHEN f.taken_at IS NOT NULL AND a.date_source <> 'manual' THEN 'import' ELSE a.date_source END,
    latitude = coalesce(f.latitude, a.latitude),
    longitude = coalesce(f.longitude, a.longitude),
    description = f.description,
    rating = f.rating
FROM photo_import_assets f
WHERE f.file_id = a.file_id AND a.file_id = ANY(sqlc.arg(ids)::bigint[])
RETURNING a.file_id;

-- A Live Photo the source paired: the video under its still, whether the
-- files carry Apple's identifier or not. Either half may be the one just
-- indexed.
-- name: LinkImportedLive :many
UPDATE photo_assets v SET parent_id = f.file_id, role = 'live'
FROM photo_import_assets f
WHERE f.live_video = v.file_id AND (f.file_id = ANY(sqlc.arg(ids)::bigint[]) OR f.live_video = ANY(sqlc.arg(ids)::bigint[]))
  AND EXISTS (SELECT 1 FROM photo_assets s WHERE s.file_id = f.file_id)
  AND v.parent_id IS DISTINCT FROM f.file_id
RETURNING v.file_id;

-- name: PhotoSpineIn :many
-- Files' Timeline view of one folder: a view of the timeline narrowed to
-- the areas the folder shows (keys and paths in pairs: a storage, and the
-- folder or file of it; path '' is all of it), as listing shows them.
SELECT i.file_id, (i.taken_local::date - date '1970-01-01')::int AS day, i.shape FROM photo_items i
JOIN fs_entries e ON e.id = i.file_id
WHERE i.user_id = sqlc.arg(user_id)::bigint AND i.shown
  AND i.source_id = ANY(sqlc.arg(sources)::bigint[])
  AND CASE sqlc.arg(view)::text
        WHEN 'hidden' THEN i.hidden
        WHEN 'archive' THEN i.archived AND NOT i.hidden
        WHEN 'favourites' THEN NOT i.hidden AND EXISTS (SELECT 1 FROM favourites f WHERE f.user_id = i.user_id AND f.file_id = i.file_id)
        WHEN 'videos' THEN i.video AND NOT i.archived AND NOT i.hidden
        ELSE NOT i.archived AND NOT i.hidden END
  AND EXISTS (SELECT 1 FROM unnest(sqlc.arg(keys)::text[]) WITH ORDINALITY AS a(k, n)
              JOIN unnest(sqlc.arg(paths)::text[]) WITH ORDINALITY AS b(p, n) USING (n)
              WHERE e.storage_key = a.k AND (b.p = '' OR e.path = b.p OR starts_with(e.path, b.p || '/')))
ORDER BY i.taken_local DESC, i.file_id DESC;
