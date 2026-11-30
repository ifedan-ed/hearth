-- Sync: a client's page of changes (FeedEntries, FeedGone) from the
-- middle of the heavy account's feed.
\set after random(1, 30000)
SELECT * FROM fs_entries e
WHERE e.storage_key = 'home:1' AND e.change_seq > :after AND e.change_seq <= :after + 100000
  AND ('' = '' OR e.path = '' OR left(e.path, length('') + 1) = '' || '/')
  AND NOT EXISTS (SELECT 1 FROM unnest('{}'::text[]) AS x(p) WHERE left(e.path, length(x.p) + 1) = x.p || '/')
ORDER BY e.change_seq, e.id LIMIT 500;
SELECT * FROM fs_gone WHERE storage_key = 'home:1' AND seq > :after AND seq <= :after + 100000 ORDER BY seq, entry_id LIMIT 500;
