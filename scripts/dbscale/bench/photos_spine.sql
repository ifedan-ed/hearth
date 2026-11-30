-- Photos: the timeline's spine (PhotoSpineMain), every photo of the
-- heavy account (20,000 from scripts/photogen).
SELECT file_id, (taken_local::date - date '1970-01-01')::int AS day, shape FROM photo_items
WHERE user_id = 1 AND shown AND NOT archived AND NOT hidden
  AND source_id = ANY(ARRAY(SELECT id FROM photo_sources WHERE user_id = 1)) AND (video OR NOT false)
ORDER BY taken_local DESC, file_id DESC;
