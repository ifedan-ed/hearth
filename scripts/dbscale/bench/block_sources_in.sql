-- Block transfer: which of a manifest's chunks a mount that is part of a
-- storage holds (BlockSourcesIn: a share): the same 850 chunk hashes,
-- looked for from the files of one top folder of the heavy account's home
-- only, never from the storage's chunk index. blocks.sql fills the rows.
\set n random(1, 20)
WITH want AS MATERIALIZED (
  SELECT array_agg(h) AS a FROM (
    SELECT sha256(m.content_hash || int4send(i)) AS h
    FROM (SELECT s.content_hash FROM sync_manifests s JOIN fs_entries f ON f.id = s.file_id
          WHERE s.storage_key = 'home:1' AND starts_with(f.path, 'Documents/') ORDER BY s.size DESC OFFSET :n LIMIT 1) m,
         generate_series(0, 424) i
    UNION ALL SELECT sha256(int4send(i + :n * 1000)) FROM generate_series(0, 424) i) x)
  SELECT DISTINCT ON (c.chunk_hash) c.chunk_hash, c.content_hash, c.off, c.len, e.id, e.path
  FROM fs_entries e
  CROSS JOIN LATERAL (
    SELECT m.chunk_hash, m.content_hash, m.storage_key, m.off, m.len FROM sync_manifest_chunks m
    WHERE m.file_id = e.id AND m.content_hash = e.content_hash
    OFFSET 0) c
  WHERE e.storage_key = 'home:1'
  AND (e.path = 'Documents' OR starts_with(e.path, 'Documents' || '/'))
  AND NOT e.is_dir AND e.size >= 8388609 AND e.content_hash IS NOT NULL
  AND c.chunk_hash IN (SELECT unnest((SELECT a FROM want)::bytea[]))
  AND c.storage_key = e.storage_key
  AND EXISTS (SELECT 1 FROM fs_entries r WHERE r.id = (SELECT id FROM fs_entries WHERE storage_key = 'home:1' AND path = 'Documents') AND r.storage_key = 'home:1' AND r.path = 'Documents')
  AND NOT EXISTS (SELECT 1 FROM fs_entries x WHERE x.id = ANY(ARRAY(SELECT id FROM fs_entries WHERE storage_key = 'home:1' AND path IN ('Photos', 'Photos/Camera'))) AND x.storage_key = e.storage_key
                  AND starts_with(x.path, 'Documents' || '/')
                  AND (e.path = x.path OR starts_with(e.path, x.path || '/')))
  ORDER BY c.chunk_hash, (e.id = 0) DESC, e.id;
