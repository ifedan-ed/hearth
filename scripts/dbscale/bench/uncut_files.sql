-- Block transfer: the next large files without a manifest (UncutFiles,
-- the cutting backlog's walk every ten minutes). blocks.sql fills the
-- rows.
\set after random(1, 50000)
SELECT e.id, e.storage_key, e.path, e.etag FROM fs_entries e
WHERE NOT e.is_dir AND e.size >= 8388609 AND e.id > :after
  AND e.content_hash IS NOT NULL
  AND split_part(e.storage_key, ':', 1) = ANY(ARRAY['home', 'tf', 'lib'])
  AND NOT EXISTS (SELECT 1 FROM sync_manifests m WHERE m.file_id = e.id AND m.content_hash = e.content_hash AND m.storage_key = e.storage_key)
ORDER BY e.id LIMIT 500;
