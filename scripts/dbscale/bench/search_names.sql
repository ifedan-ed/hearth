-- Files: search by name (SearchNamesPage) in the heavy account, a common word.
-- SearchNamesPage's first page (the header's 8, one more to know of a next).
SELECT e.*, lower(e.name) = lower('budget') AS exact FROM fs_entries e
WHERE e.storage_key = ANY(ARRAY['home:1']) AND e.path <> '' AND lower(e.name) LIKE '%' || lower('budget') || '%'
  AND EXISTS (SELECT 1 FROM (SELECT unnest(ARRAY['home:1']) AS k, unnest(ARRAY['']) AS r) m
              WHERE m.k = e.storage_key AND (m.r = '' OR e.path = m.r OR starts_with(e.path, m.r || '/')))
ORDER BY lower(e.name) = lower('budget') DESC, e.mtime DESC, e.id DESC LIMIT 9;
