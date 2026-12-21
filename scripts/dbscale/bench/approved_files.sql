-- ApprovedSpaceFiles for a 200-file folder after spaces.sql. Expect 140
-- current and 40 historical matches. The 20 remaining files are hidden.
\set n random(1, 100)
SELECT e.id, e.etag, m.library_id, coalesce(v.version_id, 0)::bigint AS version_id,
       coalesce(v.size, e.size)::bigint AS size, coalesce(v.mtime, e.mtime)::timestamptz AS mtime
FROM space_approved_files a JOIN fs_entries e ON e.id = a.file_id
JOIN space_doc_meta m ON m.file_id = e.id
JOIN space_libraries l ON l.id = m.library_id AND l.storage_key = e.storage_key
LEFT JOIN LATERAL (
    SELECT h.version_id, h.size, h.mtime FROM file_versions h
    WHERE a.etag <> e.etag AND a.content_hash IS DISTINCT FROM e.content_hash
      AND h.file_id = a.file_id AND h.content_hash = a.content_hash
    ORDER BY h.version_id DESC LIMIT 1
) v ON true
WHERE a.file_id = ANY(ARRAY(
    SELECT (SELECT min(file_id) FROM space_doc_meta) + (:n - 1) * 200 + g
    FROM generate_series(0, 199) g
)::bigint[])
  AND (m.approval = 'approved' OR m.approved_at IS NOT NULL)
  AND (a.etag = e.etag OR a.content_hash = e.content_hash OR v.version_id IS NOT NULL);
