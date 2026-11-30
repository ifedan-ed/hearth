-- Sync: a first listing's page (TreeEntries) of the heavy account.
\set after random(1, 100000)
SELECT * FROM fs_entries e
WHERE e.storage_key = 'home:1' AND e.id > :after
  AND ('' = '' OR e.path = '' OR left(e.path, length('') + 1) = '' || '/')
  AND NOT EXISTS (SELECT 1 FROM unnest('{}'::text[]) AS x(p) WHERE left(e.path, length(x.p) + 1) = x.p || '/')
ORDER BY e.id LIMIT 1000;
