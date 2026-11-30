-- The photo importers (internal/photoimport, migration 48).

-- -------------------------------------------------------------- facts --

-- name: PhotoImportFacts :many
SELECT * FROM photo_import_assets WHERE user_id = $1 AND source = $2;

-- name: PutPhotoImportFacts :exec
INSERT INTO photo_import_assets (user_id, file_id, source, source_asset, taken_at, taken_local, tz_offset, latitude, longitude,
    description, rating, favourite, archived, stack, stack_primary)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
ON CONFLICT (user_id, file_id) DO UPDATE SET source = EXCLUDED.source, source_asset = EXCLUDED.source_asset,
    taken_at = EXCLUDED.taken_at, taken_local = EXCLUDED.taken_local, tz_offset = EXCLUDED.tz_offset,
    latitude = EXCLUDED.latitude, longitude = EXCLUDED.longitude, description = EXCLUDED.description,
    rating = EXCLUDED.rating, favourite = EXCLUDED.favourite, archived = EXCLUDED.archived, stack = EXCLUDED.stack,
    stack_primary = EXCLUDED.stack_primary, updated_at = now();

-- name: SetPhotoImportLive :exec
UPDATE photo_import_assets SET live_video = sqlc.narg(video) WHERE user_id = $1 AND file_id = $2;

-- name: SetPhotoImportMarks :exec
UPDATE photo_import_assets SET fav_applied = sqlc.narg(fav), arch_applied = sqlc.narg(arch) WHERE user_id = $1 AND file_id = $2;

-- name: SetPhotoImportPeople :exec
UPDATE photo_import_assets SET people = $3 WHERE user_id = $1 AND file_id = $2;

-- ------------------------------------------------------ what is there --

-- Files of one storage (a person's own) by id, with what a copy is
-- checked against; trashed files are in another storage and so are not
-- found (what the person deleted counts as removed).
-- name: ImportEntries :many
SELECT id, path, etag, size, content_hash FROM fs_entries
WHERE storage_key = $1 AND id = ANY(sqlc.arg(ids)::bigint[]) AND NOT is_dir;

-- Pictures Photos has read in one storage, by the SHA-1 an import's
-- source names (Immich's checksum), so a photo already there is not
-- downloaded again.
-- name: ImportFilesBySha1 :many
SELECT a.sha1, e.id, e.etag, e.size FROM photo_assets a JOIN fs_entries e ON e.id = a.file_id
WHERE e.storage_key = $1 AND a.sha1 = ANY(sqlc.arg(sums)::bytea[]);

-- Files of one storage of these sizes that Photos has not hashed (outside
-- its sources, or not read yet): hashed on the spot, so a duplicate
-- anywhere in the person's files is found without a download.
-- name: ImportUnhashedOfSizes :many
SELECT e.id, e.size, e.etag FROM fs_entries e LEFT JOIN photo_assets a ON a.file_id = e.id
WHERE e.storage_key = $1 AND NOT e.is_dir AND e.size = ANY(sqlc.arg(sizes)::bigint[]) AND a.sha1 IS NULL;

-- name: ImportArchived :many
SELECT file_id, archived FROM photo_items WHERE user_id = $1 AND file_id = ANY(sqlc.arg(ids)::bigint[]);

-- ------------------------------------------------------------ albums --

-- name: PutPhotoImportAlbum :exec
INSERT INTO photo_import_albums (user_id, source, album, name, description, sort_order, cover, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (user_id, source, album) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description,
    sort_order = EXCLUDED.sort_order, cover = EXCLUDED.cover, updated_at = EXCLUDED.updated_at;

-- name: ClearPhotoImportAlbumAssets :exec
DELETE FROM photo_import_album_assets WHERE user_id = $1 AND source = $2 AND album = $3;

-- name: AddPhotoImportAlbumAssets :exec
INSERT INTO photo_import_album_assets (user_id, source, album, file_id, position)
SELECT $1, $2, $3, f, p FROM unnest(sqlc.arg(files)::bigint[]) WITH ORDINALITY AS t(f, p)
ON CONFLICT DO NOTHING;

-- ------------------------------------------------------------ people --

-- name: PutPhotoImportPerson :exec
INSERT INTO photo_import_people (user_id, source, person, name, birth_date, hidden, favourite, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (user_id, source, person) DO UPDATE SET name = EXCLUDED.name, birth_date = EXCLUDED.birth_date,
    hidden = EXCLUDED.hidden, favourite = EXCLUDED.favourite, updated_at = EXCLUDED.updated_at;

-- name: ClearPhotoImportFaces :exec
DELETE FROM photo_import_faces WHERE user_id = $1 AND file_id = $2;

-- name: AddPhotoImportFace :exec
INSERT INTO photo_import_faces (user_id, file_id, source, face, person, x1, y1, x2, y2, image_width, image_height)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT DO NOTHING;

-- ----------------------------------------------------------- nightly --

-- name: PutPhotoImportSource :exec
INSERT INTO photo_import_sources (user_id, importer, url, key_sealed, albums, people) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, importer) DO UPDATE SET url = EXCLUDED.url, key_sealed = EXCLUDED.key_sealed,
    albums = EXCLUDED.albums, people = EXCLUDED.people, last_started = NULL, last_finished = NULL, last_error = '', last_report = NULL;

-- name: DeletePhotoImportSource :execrows
DELETE FROM photo_import_sources WHERE user_id = $1 AND importer = $2;

-- name: PhotoImportSources :many
SELECT s.*, u.username FROM photo_import_sources s JOIN users u ON u.id = s.user_id ORDER BY u.username;

-- name: PhotoImportSource :one
SELECT s.*, u.username FROM photo_import_sources s JOIN users u ON u.id = s.user_id WHERE s.user_id = $1 AND s.importer = $2;

-- name: StartPhotoImportSource :exec
UPDATE photo_import_sources SET last_started = now() WHERE user_id = $1 AND importer = $2;

-- name: FinishPhotoImportSource :exec
UPDATE photo_import_sources SET last_finished = now(), last_error = $3, last_report = $4 WHERE user_id = $1 AND importer = $2;
