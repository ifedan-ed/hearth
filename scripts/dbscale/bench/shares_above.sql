-- Files: the shares of the folders above a file (SharesAbove), for the
-- Sharing section's "who has access and why".
-- (The slice is spaced, [1 : i]: pgbench reads ":i" as a variable.)
\set f random(1, 100000)
SELECT s.*, e.storage_key, e.path AS item_path, e.name AS item_name, e.is_dir,
       coalesce(wu.username, '') AS with_username, coalesce(wu.display_name, '') AS with_user_display, coalesce(wu.kind, '') AS with_user_kind,
       coalesce(g.name, '') AS with_group_name, coalesce(t.name, '') AS with_team_name,
       o.username AS owner_username, o.display_name AS owner_display
FROM fs_entries e
JOIN shares s ON s.file_id = e.id
JOIN users o ON o.id = s.owner_id
LEFT JOIN users wu ON wu.id = s.with_user_id
LEFT JOIN groups g ON g.id = s.with_group_id
LEFT JOIN teams t ON t.id = s.with_team_id
WHERE e.storage_key = (SELECT storage_key FROM fs_entries WHERE id >= :f ORDER BY id LIMIT 1)
  AND e.path = ANY(ARRAY(SELECT array_to_string(x.p[1 : i], '/') FROM (SELECT string_to_array(path, '/') AS p FROM fs_entries WHERE id >= :f ORDER BY id LIMIT 1) x,
                         generate_series(1, array_length(x.p, 1) - 1) i))
  AND (s.expires_at IS NULL OR s.expires_at > now())
ORDER BY length(e.path), s.id;
