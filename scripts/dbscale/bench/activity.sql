-- Activity: a person's newest 50 (ListActivity).
\set u random(1, 200)
SELECT a.*, coalesce(u.username, '') AS actor, coalesce(u.display_name, '') AS actor_name
FROM activities a LEFT JOIN users u ON u.id = a.actor_id
WHERE a.user_ids @> ARRAY[:u::bigint] AND (0::bigint = 0 OR a.id < 0::bigint)
  AND (NULL::bigint IS NULL OR a.file_id = NULL::bigint)
ORDER BY a.id DESC LIMIT 50;
