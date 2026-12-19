-- ItemSignOffLevels after spaces.sql. Use the sign-off form's full batch.
\set n random(1, 180)
WITH people AS (
    SELECT id, kind FROM users
    WHERE id = ANY(ARRAY(SELECT generate_series(:n::bigint, :n::bigint + 19))) AND disabled_at IS NULL
), principals AS (
    SELECT id, 'user'::text AS kind, id AS principal FROM people
    UNION ALL
    SELECT id, 'everyone', 0 FROM people WHERE kind <> 'guest'
    UNION ALL
    SELECT p.id, 'group', m.group_id FROM people p JOIN group_members m ON m.user_id = p.id
    UNION ALL
    SELECT p.id, 'team', m.team_id FROM people p JOIN team_members m ON m.user_id = p.id
    UNION ALL
    SELECT p.id, 'team_admins', m.team_id FROM people p JOIN team_members m ON m.user_id = p.id
    WHERE m.role IN ('owner', 'admin')
)
  SELECT p.id AS user_id, max(g.level)::smallint AS level
FROM principals p JOIN acl_grants g ON g.kind = p.kind AND g.principal_id = p.principal
JOIN acl_scopes sc ON sc.id = g.scope_id
JOIN spaces s ON s.id = sc.space_id AND s.scope_id = g.scope_id
WHERE s.slug = 'dbscale-approvals'
GROUP BY p.id;
