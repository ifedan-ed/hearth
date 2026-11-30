-- Files: search by name for something rare (one file).
SELECT * FROM fs_entries
WHERE storage_key = ANY(ARRAY['home:1']) AND path <> '' AND lower(name) LIKE '%' || lower('IMG_04711') || '%'
ORDER BY (lower(name) = lower('IMG_04711')) DESC, mtime DESC LIMIT 60;
