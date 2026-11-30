-- Photos: a window of 200 tiles (PhotoWindow) somewhere in the timeline.
\set o random(0, 19000)
SELECT a.file_id, a.thumbhash, a.taken_local, a.kind, a.duration_ms, a.width, a.height, a.sha256, e.etag,
       EXISTS (SELECT 1 FROM favourites f WHERE f.user_id = 1 AND f.file_id = a.file_id) AS favourite,
       coalesce((SELECT bit_or(CASE c.role WHEN 'live' THEN 1 ELSE 2 END) FROM photo_assets c WHERE c.parent_id = a.file_id), 0)::int AS pairs,
       i.archived, i.hidden
FROM photo_assets a JOIN fs_entries e ON e.id = a.file_id
JOIN photo_items i ON i.file_id = a.file_id AND i.user_id = 1
WHERE a.file_id = ANY(ARRAY(SELECT file_id FROM photo_items WHERE user_id = 1 ORDER BY file_id OFFSET :o LIMIT 200))
  AND (0::bigint = 0 OR EXISTS (SELECT 1 FROM photo_libraries l WHERE l.user_id = 1 AND l.version = 0));
