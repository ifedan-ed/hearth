-- blocks.sql: block transfer's rows on top of fill.sql (docs/sync-api.md
-- section 21), for measuring its two queries: about one file in fifty is
-- made large (8 MiB and a byte to 2 GiB), nine in ten of those get a
-- manifest and its index rows (a chunk per 2.4 MiB, hashes derived from
-- the content's hash and the chunk's number, so a bench script can name
-- them; the manifests' own lists are left empty, under the mark that
-- allows it, since neither query reads them). About 1,700 manifests and
-- 330,000 index rows.
--
--   docker exec -i CONTAINER psql -U hearth -d hearth -X -q < blocks.sql
\set ON_ERROR_STOP on
SELECT setseed(0.21);
BEGIN;
UPDATE fs_entries SET size = 8388609 + (random() ^ 3 * 2e9)::bigint
WHERE NOT is_dir AND content_hash IS NOT NULL AND id % 50 = 0 AND split_part(storage_key, ':', 1) = 'home';

INSERT INTO sync_manifests (file_id, storage_key, content_hash, size, mark, hashes, sizes)
SELECT e.id, e.storage_key, e.content_hash, e.size, 'large', ''::bytea, ''::bytea
FROM fs_entries e WHERE NOT e.is_dir AND e.size >= 8388609 AND e.id % 500 <> 0;

INSERT INTO sync_manifest_chunks (file_id, chunk_hash, storage_key, content_hash, off, len)
SELECT m.file_id, sha256(m.content_hash || int4send(i)), m.storage_key, m.content_hash, i::bigint * 2516582, 2516582
FROM sync_manifests m CROSS JOIN LATERAL generate_series(0, (m.size / 2516582)::int) i;
COMMIT;
ANALYZE fs_entries, sync_manifests, sync_manifest_chunks;
