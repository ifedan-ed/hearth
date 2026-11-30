-- Activity: one file's (the details pane).
\set f random(1000, 90000)
SELECT a.*, coalesce(u.username, '') AS actor, coalesce(u.display_name, '') AS actor_name
FROM activities a LEFT JOIN users u ON u.id = a.actor_id
WHERE a.user_ids @> ARRAY[1::bigint] AND (0::bigint = 0 OR a.id < 0::bigint)
  AND (:f::bigint IS NULL OR a.file_id = :f::bigint)
ORDER BY a.id DESC LIMIT 50;
