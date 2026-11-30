-- The content index: the calendars and address books a person reads
-- (ReadableCollections), asked on every search (scripts/dbscale/pim.sql
-- fills them).
\set u random(1, 200)
SELECT r.id, r.kind, r.owner_id, coalesce(nullif(p.name, ''), r.name)::text AS name,
    r.timezone, (SELECT u.timezone FROM users u WHERE u.id = :u)::text AS user_zone
FROM (
    SELECT c.id, c.kind, c.owner_id, c.name, c.timezone FROM pim_collections c WHERE c.owner_id = :u
    UNION
    SELECT c.id, c.kind, c.owner_id, c.name, c.timezone FROM pim_shares s JOIN pim_collections c ON c.id = s.collection_id
    WHERE s.with_user_id = :u
    UNION
    SELECT c.id, c.kind, c.owner_id, c.name, c.timezone FROM group_members gm JOIN pim_shares s ON s.with_group_id = gm.group_id
    JOIN pim_collections c ON c.id = s.collection_id WHERE gm.user_id = :u
    UNION
    SELECT c.id, c.kind, c.owner_id, c.name, c.timezone FROM team_members tm JOIN pim_shares s ON s.with_team_id = tm.team_id
    JOIN pim_collections c ON c.id = s.collection_id WHERE tm.user_id = :u
) r
LEFT JOIN pim_prefs p ON p.collection_id = r.id AND p.user_id = :u
WHERE r.kind <> 'subscription';
