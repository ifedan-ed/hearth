-- Hearth's one rights model (internal/acl): scopes of grants, used by
-- Spaces, Tables, Forms and Collectives. Spaces' own questions of them (a
-- person's level in every scope of a space) are in spaces.sql.

-- name: CreateScope :one
INSERT INTO acl_scopes (space_id) VALUES ($1) RETURNING id;

-- A scope is removed only with the space it belongs to named (NULL: none),
-- so a wrong id can never remove another space's scope.
-- name: DeleteScope :exec
DELETE FROM acl_scopes WHERE id = $1 AND space_id IS NOT DISTINCT FROM sqlc.narg(space_id)::bigint;

-- name: AddGrant :exec
INSERT INTO acl_grants (scope_id, kind, principal_id, level) VALUES ($1, $2, $3, $4)
ON CONFLICT (scope_id, kind, principal_id) DO UPDATE SET level = EXCLUDED.level;

-- name: ClearGrants :exec
DELETE FROM acl_grants WHERE scope_id = $1;

-- Holds a scope's grants still while one change of them is worked out and
-- written (internal/acl, Merged).
-- name: LockScope :exec
SELECT id FROM acl_scopes WHERE id = $1 FOR NO KEY UPDATE;

-- The grants of a scope with the names of whom they are for.
-- name: ScopeGrants :many
SELECT g.kind, g.principal_id, g.level,
       COALESCE(CASE g.kind
           WHEN 'user' THEN (SELECT COALESCE(NULLIF(u.display_name, ''), u.username) FROM users u WHERE u.id = g.principal_id)
           WHEN 'group' THEN (SELECT gr.name FROM groups gr WHERE gr.id = g.principal_id)
           WHEN 'team' THEN (SELECT t.name FROM teams t WHERE t.id = g.principal_id)
           WHEN 'team_admins' THEN (SELECT t.name FROM teams t WHERE t.id = g.principal_id)
           ELSE '' END, '')::text AS name
FROM acl_grants g WHERE g.scope_id = $1
ORDER BY g.level DESC, g.kind, g.principal_id;

-- A person's level in each of these scopes: by name, through a group or
-- team, as a team's owner or admin, or as everyone (not guests). The
-- primary key (scope_id, ...) answers each scope.
-- name: LevelsIn :many
SELECT g.scope_id, max(g.level)::smallint AS level
FROM acl_grants g
WHERE g.scope_id = ANY(sqlc.arg(scopes)::bigint[]) AND (
       (g.kind = 'user' AND g.principal_id = sqlc.arg(user_id)::bigint)
    OR (g.kind = 'everyone' AND NOT sqlc.arg(guest)::boolean)
    OR (g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (g.kind = 'team_admins' AND g.principal_id IN (
            SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint AND role IN ('owner', 'admin'))))
GROUP BY g.scope_id;

-- Everyone a scope gives at least a level to, by name, group, team or a
-- team's owners and admins (not "everyone": that is not a list of people):
-- who is asked to approve.
-- name: ScopeUsers :many
SELECT DISTINCT u.id FROM acl_grants g JOIN users u ON (
       (g.kind = 'user' AND u.id = g.principal_id)
    OR (g.kind = 'group' AND u.id IN (SELECT user_id FROM group_members WHERE group_id = g.principal_id))
    OR (g.kind = 'team' AND u.id IN (SELECT user_id FROM team_members WHERE team_id = g.principal_id))
    OR (g.kind = 'team_admins' AND u.id IN (SELECT user_id FROM team_members WHERE team_id = g.principal_id AND role IN ('owner', 'admin'))))
WHERE g.scope_id = $1 AND g.level >= sqlc.arg(min_level)::smallint AND u.disabled_at IS NULL
ORDER BY u.id LIMIT 200;

-- The people a scope gives a level to, each once with the strongest level
-- any of their grants gives (by name, group, team or a team's owners and
-- admins; "everyone" is not a list of people), by name: who is in a space,
-- for its Members screen. Capped, as a long list is read by its search.
-- name: ScopePeople :many
SELECT u.id, u.username, COALESCE(NULLIF(u.display_name, ''), u.username)::text AS name, max(g.level)::smallint AS level
FROM acl_grants g JOIN users u ON (
       (g.kind = 'user' AND u.id = g.principal_id)
    OR (g.kind = 'group' AND u.id IN (SELECT user_id FROM group_members WHERE group_id = g.principal_id))
    OR (g.kind = 'team' AND u.id IN (SELECT user_id FROM team_members WHERE team_id = g.principal_id))
    OR (g.kind = 'team_admins' AND u.id IN (SELECT user_id FROM team_members WHERE team_id = g.principal_id AND role IN ('owner', 'admin'))))
WHERE g.scope_id = $1 AND u.disabled_at IS NULL
GROUP BY u.id, u.username, u.display_name
ORDER BY max(g.level) DESC, lower(COALESCE(NULLIF(u.display_name, ''), u.username))
LIMIT 500;

-- Whether a grant's holder exists, and whether it is a person whose account
-- is disabled: they keep their grants, and can use none meanwhile.
-- name: PrincipalExists :one
SELECT CASE sqlc.arg(kind)::text
    WHEN 'user' THEN EXISTS (SELECT 1 FROM users WHERE id = sqlc.arg(id)::bigint)
    WHEN 'group' THEN EXISTS (SELECT 1 FROM groups WHERE id = sqlc.arg(id)::bigint)
    WHEN 'team' THEN EXISTS (SELECT 1 FROM teams WHERE id = sqlc.arg(id)::bigint)
    WHEN 'team_admins' THEN EXISTS (SELECT 1 FROM teams WHERE id = sqlc.arg(id)::bigint)
    WHEN 'everyone' THEN sqlc.arg(id)::bigint = 0
    ELSE false END::boolean AS found,
    (sqlc.arg(kind)::text = 'user' AND EXISTS (SELECT 1 FROM users WHERE id = sqlc.arg(id)::bigint AND disabled_at IS NOT NULL))::boolean AS disabled;
