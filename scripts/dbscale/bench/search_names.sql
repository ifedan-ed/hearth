-- Files: search by name (SearchNames) in the heavy account, a common word.
SELECT * FROM fs_entries
WHERE storage_key = ANY(ARRAY['home:1']) AND path <> '' AND lower(name) LIKE '%' || lower('budget') || '%'
ORDER BY (lower(name) = lower('budget')) DESC, mtime DESC LIMIT 60;
