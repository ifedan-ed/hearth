-- name: CreateTeam :one
INSERT INTO teams (name, description, created_by) VALUES ($1, $2, $3) RETURNING *;

-- name: GetTeam :one
SELECT * FROM teams WHERE id = $1;

-- name: UpdateTeam :exec
UPDATE teams SET name = $2, description = $3 WHERE id = $1;

-- name: DeleteTeam :exec
DELETE FROM teams WHERE id = $1;

-- name: TeamsOfUser :many
SELECT t.*, m.role, (SELECT count(*) FROM team_members x WHERE x.team_id = t.id)::bigint AS members
FROM team_members m JOIN teams t ON t.id = m.team_id
WHERE m.user_id = $1 ORDER BY lower(t.name);

-- name: TeamRole :one
SELECT role FROM team_members WHERE team_id = $1 AND user_id = $2;

-- name: ListTeamMembers :many
SELECT u.id, u.username, u.display_name, u.kind, m.role FROM team_members m JOIN users u ON u.id = m.user_id
WHERE m.team_id = $1 ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, lower(u.username);

-- name: UpsertTeamMember :exec
INSERT INTO team_members (team_id, user_id, role) VALUES ($1, $2, $3)
ON CONFLICT (team_id, user_id) DO UPDATE SET role = EXCLUDED.role;

-- name: RemoveTeamMember :exec
DELETE FROM team_members WHERE team_id = $1 AND user_id = $2;

-- Two owners leaving at the same moment take turns, so the second counts
-- what the first left (teams.lastOwner).
-- name: LockTeam :exec
SELECT id FROM teams WHERE id = $1 FOR NO KEY UPDATE;

-- name: CountTeamOwners :one
SELECT count(*) FROM team_members WHERE team_id = $1 AND role = 'owner';

-- Teams of this person with no other owner: deleting the person would leave
-- them ownerless, so their ownership passes on first (users.Delete).
-- name: TeamsSolelyOwnedBy :many
SELECT m.team_id FROM team_members m
WHERE m.user_id = $1
  AND NOT EXISTS (SELECT 1 FROM team_members o WHERE o.team_id = m.team_id AND o.role = 'owner' AND o.user_id <> $1);

-- The member who takes over a team whose owner leaves: its longest-serving
-- admin, else its longest-serving member; somebody whose account is
-- disabled only when nobody else is left. Never a guest, who can only be a
-- member (teams.SetMember): a team of guests alone stays without an owner.
-- name: PromoteSuccessorOwner :exec
UPDATE team_members SET role = 'owner'
WHERE (team_id, user_id) = (
    SELECT s.team_id, s.user_id FROM team_members s JOIN users u ON u.id = s.user_id
    WHERE s.team_id = $1 AND s.user_id <> $2 AND u.kind = 'user'
    ORDER BY u.disabled_at IS NOT NULL, CASE s.role WHEN 'admin' THEN 0 ELSE 1 END, s.added_at
    LIMIT 1);

-- name: DeleteTeamsWithoutMembers :exec
DELETE FROM teams t WHERE t.id = ANY(sqlc.arg(ids)::bigint[])
  AND NOT EXISTS (SELECT 1 FROM team_members m WHERE m.team_id = t.id);

-- name: ListAllTeams :many
SELECT t.id, t.name, (SELECT count(*) FROM team_members m WHERE m.team_id = t.id)::bigint AS members
FROM teams t ORDER BY lower(t.name);
