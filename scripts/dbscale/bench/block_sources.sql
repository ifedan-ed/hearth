-- Block transfer: which of a manifest's chunks a mount that is a whole
-- storage holds (BlockSources, at every start, status and finish of a
-- block upload): 850 chunk hashes (a 2 GiB file's), half of them in a
-- file of the heavy account's home, half nowhere. blocks.sql fills the
-- rows.
\set n random(1, 20)
WITH want AS MATERIALIZED (
  SELECT array_agg(h) AS a FROM (
    SELECT sha256(m.content_hash || int4send(i)) AS h
    FROM (SELECT content_hash FROM sync_manifests WHERE storage_key = 'home:1' ORDER BY size DESC OFFSET :n LIMIT 1) m,
         generate_series(0, 424) i
    UNION ALL SELECT sha256(int4send(i + :n * 1000)) FROM generate_series(0, 424) i) x)
  SELECT DISTINCT ON (c.chunk_hash) c.chunk_hash, c.content_hash, c.off, c.len, e.id, e.path
  FROM sync_manifest_chunks c
  JOIN fs_entries e ON e.id = c.file_id AND e.storage_key = c.storage_key AND e.content_hash = c.content_hash
  WHERE c.storage_key = 'home:1'
  AND c.chunk_hash = ANY((SELECT a FROM want)::bytea[])
  AND NOT e.is_dir
  AND EXISTS (SELECT 1 FROM fs_entries r WHERE r.id = (SELECT id FROM fs_entries WHERE storage_key = 'home:1' AND path = '') AND r.storage_key = 'home:1' AND r.path = '')
  AND NOT EXISTS (SELECT 1 FROM fs_entries x WHERE x.id = ANY(ARRAY(SELECT id FROM fs_entries WHERE storage_key = 'home:1' AND path IN ('Photos/Camera'))) AND x.storage_key = e.storage_key
                  AND (e.path = x.path OR starts_with(e.path, x.path || '/')))
  ORDER BY c.chunk_hash, (e.id = 0) DESC, e.id;
