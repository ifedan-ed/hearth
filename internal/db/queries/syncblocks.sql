-- Block transfer's manifests and chunk index (docs/sync-api.md section 21;
-- internal/files blocks.go and blockcut.go are the only callers). Both are
-- derived from files' bytes and keyed by the file's entry: a lookup finds
-- a manifest only through the entry it was cut from, while that entry
-- still has that content on that storage (fs_entries.id, content_hash,
-- storage_key). A manifest of an entry that changed, went to the trash or
-- is gone answers nothing, and is swept.

-- name: GetManifest :one
SELECT * FROM sync_manifests WHERE file_id = $1 AND content_hash = $2 AND storage_key = $3;

-- Whether a file has a manifest (or a mark) of this content on this
-- storage, without reading it.
-- name: HasManifest :one
SELECT EXISTS (SELECT 1 FROM sync_manifests WHERE file_id = $1 AND content_hash = $2 AND storage_key = $3);

-- A file's manifest of another content or storage than this is of bytes
-- it no longer has there: removed, its index rows with it, before the new
-- one is kept. Only while the file has this content on this storage now
-- (the guard AddManifest has): a cut that finished after the file changed
-- again removes nothing, so it cannot take away what a newer cut kept.
-- name: DropOtherManifest :exec
DELETE FROM sync_manifests m WHERE m.file_id = sqlc.arg(file_id)::bigint
  AND (m.content_hash <> sqlc.arg(content_hash)::bytea OR m.storage_key <> sqlc.arg(storage_key)::text)
  AND EXISTS (SELECT 1 FROM fs_entries e WHERE e.id = sqlc.arg(file_id)::bigint AND e.storage_key = sqlc.arg(storage_key)::text
              AND e.content_hash = sqlc.arg(content_hash)::bytea);

-- A manifest made once is never changed: the same content cuts the same
-- (a second maker finds it there and adds nothing). Kept only while the
-- file still has that content on that storage: a cut that finished after
-- the file changed again keeps nothing, and so cannot displace what a
-- newer cut kept.
-- name: AddManifest :execrows
INSERT INTO sync_manifests (file_id, storage_key, content_hash, size, mark, hashes, sizes)
SELECT sqlc.arg(file_id)::bigint, sqlc.arg(storage_key)::text, sqlc.arg(content_hash)::bytea, sqlc.arg(size)::bigint,
       sqlc.arg(mark)::text, sqlc.arg(hashes)::bytea, sqlc.arg(sizes)::bytea
WHERE EXISTS (SELECT 1 FROM fs_entries e WHERE e.id = sqlc.arg(file_id)::bigint AND e.storage_key = sqlc.arg(storage_key)::text
              AND e.content_hash = sqlc.arg(content_hash)::bytea)
ON CONFLICT DO NOTHING;

-- The index rows of a manifest, one per distinct chunk (its first
-- place), in one statement from arrays.
-- name: AddManifestChunks :exec
INSERT INTO sync_manifest_chunks (file_id, chunk_hash, storage_key, content_hash, off, len)
SELECT sqlc.arg(file_id)::bigint, unnest(sqlc.arg(chunk_hashes)::bytea[]), sqlc.arg(storage_key)::text, sqlc.arg(content_hash)::bytea,
       unnest(sqlc.arg(offs)::bigint[]), unnest(sqlc.arg(lens)::int[])
ON CONFLICT DO NOTHING;

-- The two lookups of 21.6. Both are anchored in the database as it is at
-- the statement's own instant (R30: no path is remembered from before):
-- the area's root is named by its entry id and must still be on this
-- storage at the path the caller read (a root that moved since finds
-- nothing, which is slower and never wrong: without this, a folder that
-- took a moved share's old name would be searched as the share), and the
-- person's other mounts on the storage are named by their root ids, and
-- the subtrees of those that lie inside the area now are left out (they
-- are those mounts', which may not grant reading).
--
-- For a source area that is a whole storage (a home, a team folder, a
-- library: root ""): for each chunk hash asked, one current file that
-- holds it, with where. Read by (storage_key, chunk_hash) and joined to
-- the entry the row was cut from, only while it still has that content
-- there: what other storages hold never enters it, and the trash (another
-- storage key) and versions (rows of file_versions) are never found. Of
-- several files that hold a chunk the one named by prefer (the file a
-- block upload replaces, whose old content supplies most chunks in order)
-- is taken first, then the lowest id.
-- name: BlockSources :many
SELECT DISTINCT ON (c.chunk_hash) c.chunk_hash, c.content_hash, c.off, c.len, e.id, e.path
FROM sync_manifest_chunks c
JOIN fs_entries e ON e.id = c.file_id AND e.storage_key = c.storage_key AND e.content_hash = c.content_hash
WHERE c.storage_key = sqlc.arg(storage_key)::text
  AND c.chunk_hash = ANY(sqlc.arg(hashes)::bytea[])
  AND NOT e.is_dir
  AND EXISTS (SELECT 1 FROM fs_entries r WHERE r.id = sqlc.arg(root_id)::bigint AND r.storage_key = sqlc.arg(storage_key)::text AND r.path = '')
  AND NOT EXISTS (SELECT 1 FROM fs_entries x WHERE x.id = ANY(sqlc.arg(nested_ids)::bigint[]) AND x.storage_key = e.storage_key
                  AND (e.path = x.path OR starts_with(e.path, x.path || '/')))
ORDER BY c.chunk_hash, (e.id = sqlc.arg(prefer)::bigint) DESC, e.id;

-- For an area that is part of a storage (a share: the files at or below
-- its root). It starts from the area's own large files (the path's index
-- range) and reads only their index rows, by file_id: the rest of the
-- storage, which is the owner's and not the asker's to learn about, is
-- never read, so neither the answer nor its time depends on it. The inner
-- query is fenced (OFFSET 0) and asks for a file's rows by file_id alone;
-- the chunk hashes are compared outside it (as a set, so that a hash join
-- can serve a long manifest). So no plan can enter by chunk hash through
-- the storage's chunk index, whatever the planner estimates. The cost is
-- the area's own, whatever the number of hashes: its large files' index
-- rows. The literal is blocks.MinFile (smaller files have no manifest).
-- name: BlockSourcesIn :many
SELECT DISTINCT ON (c.chunk_hash) c.chunk_hash, c.content_hash, c.off, c.len, e.id, e.path
FROM fs_entries e
CROSS JOIN LATERAL (
    SELECT m.chunk_hash, m.content_hash, m.storage_key, m.off, m.len FROM sync_manifest_chunks m
    WHERE m.file_id = e.id AND m.content_hash = e.content_hash
    OFFSET 0) c
WHERE e.storage_key = sqlc.arg(storage_key)::text
  AND (e.path = sqlc.arg(root_path)::text OR starts_with(e.path, sqlc.arg(root_path)::text || '/'))
  AND NOT e.is_dir AND e.size >= 8388609 AND e.content_hash IS NOT NULL
  AND c.storage_key = e.storage_key
  AND c.chunk_hash IN (SELECT unnest(sqlc.arg(hashes)::bytea[]))
  AND EXISTS (SELECT 1 FROM fs_entries r WHERE r.id = sqlc.arg(root_id)::bigint AND r.storage_key = sqlc.arg(storage_key)::text
              AND r.path = sqlc.arg(root_path)::text)
  AND NOT EXISTS (SELECT 1 FROM fs_entries x WHERE x.id = ANY(sqlc.arg(nested_ids)::bigint[]) AND x.storage_key = e.storage_key
                  AND starts_with(x.path, sqlc.arg(root_path)::text || '/')
                  AND (e.path = x.path OR starts_with(e.path, x.path || '/')))
ORDER BY c.chunk_hash, (e.id = sqlc.arg(prefer)::bigint) DESC, e.id;

-- A manifest found to name bytes that are not its chunk (the file changed
-- behind Hearth's back while its hash was still recorded): harmless, as
-- every range read is hashed, and removed when found, its index rows
-- with it (21.9). Only the manifest of that content: a newer one stays.
-- name: DropManifest :exec
DELETE FROM sync_manifests WHERE file_id = $1 AND content_hash = $2;

-- The daily sweep: manifests whose entry is gone, has other content, or
-- is on another storage now (the trash). Batched so a large backlog
-- never holds one long statement.
-- name: SweepManifests :execrows
DELETE FROM sync_manifests m
WHERE m.file_id IN (
    SELECT s.file_id FROM sync_manifests s
    WHERE NOT EXISTS (SELECT 1 FROM fs_entries e WHERE e.id = s.file_id AND e.content_hash = s.content_hash AND e.storage_key = s.storage_key)
    LIMIT 500);

-- The files of the primary store that should have a manifest and have
-- none: at least blocksMinFile long (the literal is blocks.MinFile, as in
-- the partial index fs_entries_large this walks), their hash known. The
-- cutting job walks them in id order, as the hash job walks its files.
-- name: UncutFiles :many
SELECT e.id, e.storage_key, e.path, e.etag FROM fs_entries e
WHERE NOT e.is_dir AND e.size >= 8388609 AND e.id > sqlc.arg(after)::bigint
  AND e.content_hash IS NOT NULL
  AND split_part(e.storage_key, ':', 1) = ANY(sqlc.arg(kinds)::text[])
  AND NOT EXISTS (SELECT 1 FROM sync_manifests m WHERE m.file_id = e.id AND m.content_hash = e.content_hash AND m.storage_key = e.storage_key)
ORDER BY e.id LIMIT sqlc.arg(lim);
