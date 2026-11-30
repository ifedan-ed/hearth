-- Files: what each request resolves first, the person's mounts
-- (internal/files/mounts.go): team folders, external mounts, shares.
\set u random(1, 200)
SELECT f.id, f.name, f.quota_bytes, bit_or(a.permissions)::int AS permissions
FROM team_folders f JOIN team_folder_access a ON a.folder_id = f.id
WHERE a.team_id IN (SELECT team_id FROM team_members WHERE user_id = :u)
   OR a.group_id IN (SELECT group_id FROM group_members WHERE user_id = :u)
GROUP BY f.id ORDER BY lower(f.name);
SELECT * FROM external_mounts
WHERE owner_id = :u OR (owner_id IS NULL AND (cardinality(group_ids) = 0
       OR group_ids && ARRAY(SELECT group_id FROM group_members WHERE user_id = :u)))
ORDER BY lower(name);
