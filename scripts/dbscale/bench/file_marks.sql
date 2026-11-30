-- Files: a listing's favourites and share kinds in one statement
-- (FileMarks), for a typical folder of about 25 as one person sees it.
\set d random(300, 6000)
\set u random(1, 200)
SELECT f.file_id, 'favourite'::text AS mark FROM favourites f
WHERE f.user_id = :u AND f.file_id = ANY(ARRAY(SELECT id FROM fs_entries WHERE parent_id = (SELECT id FROM fs_entries WHERE is_dir AND id >= :d ORDER BY id LIMIT 1)))
UNION
SELECT s.file_id, s.share_type FROM shares s
WHERE s.file_id = ANY(ARRAY(SELECT id FROM fs_entries WHERE parent_id = (SELECT id FROM fs_entries WHERE is_dir AND id >= :d ORDER BY id LIMIT 1)))
  AND (s.expires_at IS NULL OR s.expires_at > now());
