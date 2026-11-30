-- Files: shares that reach a person (SharesForUser), read with the mounts
-- on every request.
\set u random(1, 200)
SELECT s.id, s.owner_id, s.file_id, s.share_type, s.permissions, s.created_at, e.storage_key, e.path AS item_path, e.name AS item_name, e.is_dir,
       e.mime, e.size, e.mtime, o.username AS owner_name, o.display_name AS owner_display, m.path AS mount_path, coalesce(m.hidden, false) AS hidden
FROM (SELECT x.id FROM shares x WHERE x.with_user_id = :u
      UNION SELECT x.id FROM shares x JOIN group_members gm ON gm.group_id = x.with_group_id WHERE gm.user_id = :u
      UNION SELECT x.id FROM shares x JOIN team_members tm ON tm.team_id = x.with_team_id WHERE tm.user_id = :u) r
JOIN shares s ON s.id = r.id
JOIN fs_entries e ON e.id = s.file_id
JOIN users o ON o.id = s.owner_id
LEFT JOIN share_mounts m ON m.share_id = s.id AND m.user_id = :u
WHERE s.owner_id <> :u AND (s.expires_at IS NULL OR s.expires_at > now())
ORDER BY s.id;
