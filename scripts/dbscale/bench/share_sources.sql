-- Files: what a person's shares made of shares rest on (ShareSources),
-- read with the mounts by those who have such a share. fill.sql makes few
-- of them, so the shares of two people stand in, whoever made them.
\set u random(1, 200)
WITH RECURSIVE up AS (
    SELECT s.id AS share_id, s.owner_id AS maker, e.storage_key, e.path, s.permissions
    FROM shares s JOIN fs_entries e ON e.id = s.file_id JOIN users o ON o.id = s.owner_id
    WHERE s.id = ANY(ARRAY(SELECT x.id FROM shares x WHERE x.with_user_id IN (:u, :u + 1))) AND o.disabled_at IS NULL
  UNION
    SELECT up.share_id, y.owner_id, up.storage_key, y.path, up.permissions & y.permissions
    FROM up CROSS JOIN LATERAL (
        SELECT s.owner_id, a.path, s.permissions
        FROM fs_entries a JOIN shares s ON s.file_id = a.id JOIN users o ON o.id = s.owner_id
        WHERE a.storage_key = up.storage_key
          AND a.path = ANY(ARRAY(SELECT array_to_string((string_to_array(up.path, '/'))[1:n], '/')
                                 FROM generate_series(1, cardinality(string_to_array(up.path, '/'))) n))
          AND s.permissions & 16 = 16 AND (s.expires_at IS NULL OR s.expires_at > now()) AND o.disabled_at IS NULL
          AND (s.with_user_id = up.maker
               OR s.with_group_id IN (SELECT gm.group_id FROM group_members gm WHERE gm.user_id = up.maker)
               OR s.with_team_id IN (SELECT tm.team_id FROM team_members tm WHERE tm.user_id = up.maker))
          AND NOT EXISTS (SELECT 1 FROM share_mounts m WHERE m.share_id = s.id AND m.user_id = up.maker AND m.hidden)
        OFFSET 0) y
    WHERE up.storage_key <> 'home:' || up.maker::text
)
SELECT DISTINCT up.share_id, up.maker, up.storage_key, up.permissions FROM up
WHERE up.storage_key = 'home:' || up.maker::text OR starts_with(up.storage_key, 'lib:') OR starts_with(up.storage_key, 'tf:');
