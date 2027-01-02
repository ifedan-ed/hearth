-- name: GetShare :one
SELECT * FROM shares WHERE id = $1;

-- The share as it is now, held until the change being made to it is
-- written: two changes at once do not undo each other.
-- name: LockShare :one
SELECT * FROM shares WHERE id = $1 FOR UPDATE;

-- name: GetShareByToken :one
SELECT * FROM shares WHERE token = $1;

-- Shares with the names of who they are with and of the item, for lists.
-- Somebody of another server has a name here when the sharer or anyone else
-- is in touch with them (internal/talk invites.go).
-- name: SharesOfFile :many
SELECT s.*, e.storage_key, e.path AS item_path, e.name AS item_name, e.is_dir,
       coalesce(wu.username, '') AS with_username, coalesce(wu.display_name, '') AS with_user_display, coalesce(wu.kind, '') AS with_user_kind,
       coalesce(g.name, '') AS with_group_name, coalesce(t.name, '') AS with_team_name,
       o.username AS owner_username, o.display_name AS owner_display
FROM shares s
JOIN fs_entries e ON e.id = s.file_id
JOIN users o ON o.id = s.owner_id
LEFT JOIN users wu ON wu.id = coalesce(s.with_user_id, (SELECT f.id FROM users f WHERE s.share_type = 'remote' AND lower(f.username) = lower('@' || s.with_text)))
LEFT JOIN groups g ON g.id = s.with_group_id
LEFT JOIN teams t ON t.id = s.with_team_id
WHERE s.file_id = $1
ORDER BY s.id;

-- name: SharesByOwner :many
SELECT s.*, e.storage_key, e.path AS item_path, e.name AS item_name, e.is_dir,
       coalesce(wu.username, '') AS with_username, coalesce(wu.display_name, '') AS with_user_display, coalesce(wu.kind, '') AS with_user_kind,
       coalesce(g.name, '') AS with_group_name, coalesce(t.name, '') AS with_team_name,
       o.username AS owner_username, o.display_name AS owner_display
FROM shares s
JOIN fs_entries e ON e.id = s.file_id
JOIN users o ON o.id = s.owner_id
LEFT JOIN users wu ON wu.id = coalesce(s.with_user_id, (SELECT f.id FROM users f WHERE s.share_type = 'remote' AND lower(f.username) = lower('@' || s.with_text)))
LEFT JOIN groups g ON g.id = s.with_group_id
LEFT JOIN teams t ON t.id = s.with_team_id
WHERE s.owner_id = $1
ORDER BY s.id DESC;

-- name: ShareExists :one
SELECT EXISTS (SELECT 1 FROM shares WHERE file_id = $1 AND share_type = $2
  AND with_user_id IS NOT DISTINCT FROM sqlc.narg(with_user_id)::bigint
  AND with_group_id IS NOT DISTINCT FROM sqlc.narg(with_group_id)::bigint
  AND with_team_id IS NOT DISTINCT FROM sqlc.narg(with_team_id)::bigint
  AND (share_type IN ('link') OR with_text = sqlc.arg(with_text)::text));

-- name: UpdateShare :one
UPDATE shares SET permissions = $2, password_hash = $3, expires_at = $4, download_limit = $5, hide_download = $6, label = $7, note = $8
WHERE id = $1 RETURNING *;

-- name: DeleteShare :exec
DELETE FROM shares WHERE id = $1;

-- What these people shared on of an entry, or of anything in it, that is
-- not in their own files: made on the strength of a share that reached
-- them. Judged again when that share goes or narrows (shares derived.go).
-- By the makers' index (shares_owner): a person's own shares are few. A
-- maker who is switched off is left alone: that ends nothing for good.
-- name: ResharesUnder :many
SELECT s.id, s.owner_id, s.file_id, s.share_type, s.permissions, e.path AS item_path, e.is_dir
FROM shares s
JOIN fs_entries e ON e.id = s.file_id
JOIN users o ON o.id = s.owner_id AND o.disabled_at IS NULL
WHERE s.owner_id = ANY(sqlc.arg(makers)::bigint[])
  AND e.storage_key = sqlc.arg(storage_key)::text
  AND (sqlc.arg(path)::text = '' OR e.path = sqlc.arg(path)::text OR starts_with(e.path, sqlc.arg(path)::text || '/'))
  AND e.storage_key <> 'home:' || s.owner_id::text
ORDER BY s.id;

-- name: SetSharePermissions :exec
UPDATE shares SET permissions = $2 WHERE id = $1;

-- Counts one full download; refuses (no row) once the limit is reached.
-- name: CountDownload :one
UPDATE shares SET download_count = download_count + 1
WHERE id = $1 AND (download_limit IS NULL OR download_count < download_limit)
RETURNING download_count;

-- name: SetShareRemoteID :exec
UPDATE shares SET remote_id = $2 WHERE id = $1;

-- Who receives a share: the user, or the members of the group or team.
-- name: ShareRecipients :many
SELECT DISTINCT x.uid::bigint FROM (
    SELECT s.with_user_id AS uid FROM shares s WHERE s.id = $1 AND s.with_user_id IS NOT NULL
    UNION SELECT gm.user_id FROM shares s JOIN group_members gm ON gm.group_id = s.with_group_id WHERE s.id = $1
    UNION SELECT tm.user_id FROM shares s JOIN team_members tm ON tm.team_id = s.with_team_id WHERE s.id = $1
) x WHERE x.uid IS NOT NULL
  -- Whose file it is has it already (SharesForUser).
  AND NOT EXISTS (SELECT 1 FROM shares s JOIN fs_entries e ON e.id = s.file_id WHERE s.id = $1 AND e.storage_key = 'home:' || x.uid::text);

-- The groups that match a search (for share autocomplete).
-- name: SearchGroups :many
SELECT id, name FROM groups WHERE strpos(lower(name), lower(sqlc.arg(q)::text)) > 0 ORDER BY lower(name) LIMIT sqlc.arg(lim);

-- name: SearchTeamsOfUser :many
SELECT t.id, t.name FROM teams t JOIN team_members m ON m.team_id = t.id
WHERE m.user_id = sqlc.arg(user_id)::bigint AND strpos(lower(t.name), lower(sqlc.arg(q)::text)) > 0
ORDER BY lower(t.name) LIMIT sqlc.arg(lim);

-- name: IsTeamMember :one
SELECT EXISTS (SELECT 1 FROM team_members WHERE team_id = $1 AND user_id = $2);

-- ---------------------------------------------------- federated (OCM) --

-- An offer already there is left exactly as it is (no row comes back):
-- the post that brings an offer is not signed in, so it must never
-- change the name or the secret of a share somebody may have accepted.
-- name: CreateRemoteShare :one
INSERT INTO remote_shares (user_id, remote_url, remote_share_id, owner, sender, name, resource_type, secret_enc, permissions, uri)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (remote_url, remote_share_id, user_id) DO NOTHING
RETURNING *;

-- name: GetRemoteShare :one
SELECT * FROM remote_shares WHERE id = $1;

-- name: RemoteSharesOfUser :many
SELECT * FROM remote_shares WHERE user_id = $1 ORDER BY id DESC;

-- name: AcceptRemoteShare :exec
UPDATE remote_shares SET accepted = true, mount_path = $2 WHERE id = $1;

-- name: DeleteRemoteShare :exec
DELETE FROM remote_shares WHERE id = $1;

-- name: RemoteSharesByProvider :many
SELECT * FROM remote_shares WHERE remote_share_id = $1;

-- name: ConnectedServers :many
SELECT * FROM connected_servers ORDER BY address;

-- name: IsConnectedServer :one
SELECT EXISTS (SELECT 1 FROM connected_servers WHERE address = $1);

-- No row comes back when it is listed already.
-- name: AddConnectedServer :one
INSERT INTO connected_servers (address) VALUES ($1) ON CONFLICT (address) DO NOTHING RETURNING *;

-- name: RemoveConnectedServer :one
DELETE FROM connected_servers WHERE id = $1 RETURNING *;

-- name: ExpiredShares :many
SELECT * FROM shares WHERE expires_at IS NOT NULL AND expires_at <= now() ORDER BY expires_at LIMIT 500;

-- The live shares of the folders above an entry, in the same storage (its
-- paths are the folders' paths, "" excluded): what reaches the entry by
-- inheritance, for "who has access and why". Each path is one probe of
-- the (storage_key, path) key, then shares_file.
-- name: SharesAbove :many
SELECT s.*, e.storage_key, e.path AS item_path, e.name AS item_name, e.is_dir,
       coalesce(wu.username, '') AS with_username, coalesce(wu.display_name, '') AS with_user_display, coalesce(wu.kind, '') AS with_user_kind,
       coalesce(g.name, '') AS with_group_name, coalesce(t.name, '') AS with_team_name,
       o.username AS owner_username, o.display_name AS owner_display
FROM fs_entries e
JOIN shares s ON s.file_id = e.id
JOIN users o ON o.id = s.owner_id
LEFT JOIN users wu ON wu.id = coalesce(s.with_user_id, (SELECT f.id FROM users f WHERE s.share_type = 'remote' AND lower(f.username) = lower('@' || s.with_text)))
LEFT JOIN groups g ON g.id = s.with_group_id
LEFT JOIN teams t ON t.id = s.with_team_id
WHERE e.storage_key = sqlc.arg(storage_key)::text AND e.path = ANY(sqlc.arg(paths)::text[])
  AND (s.expires_at IS NULL OR s.expires_at > now())
ORDER BY length(e.path), s.id;

-- The groups and teams a person is in, for showing them only the access
-- rows that concern them.
-- name: MembershipsOf :many
SELECT 'group'::text AS kind, gm.group_id AS id FROM group_members gm WHERE gm.user_id = sqlc.arg(user_id)::bigint
UNION ALL SELECT 'team'::text, tm.team_id FROM team_members tm WHERE tm.user_id = sqlc.arg(user_id)::bigint;

-- ------------------------------------------------------ share settings --

-- Whether a person adds received shares to their files by hand (Files'
-- Shared, Add to My files) instead of having them placed at once. No
-- row: placed at once.
-- name: ShareAddManually :one
SELECT coalesce((SELECT add_manually FROM share_prefs WHERE user_id = $1), false)::boolean;

-- name: SetShareAddManually :exec
INSERT INTO share_prefs (user_id, add_manually) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET add_manually = EXCLUDED.add_manually;
