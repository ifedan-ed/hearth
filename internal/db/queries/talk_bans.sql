-- People banned from a group (internal/talk bans.go; migration 00307).

-- name: TalkBan :exec
INSERT INTO talk_bans (room_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: TalkUnban :execrows
DELETE FROM talk_bans WHERE room_id = $1 AND user_id = $2;

-- Whether any of these people is banned from the room.
-- name: TalkBanned :one
SELECT EXISTS (SELECT 1 FROM talk_bans WHERE room_id = @room_id AND user_id = ANY(@users::bigint[]))::boolean;

-- A page of a group's banned people by name, and how many there are.
-- name: TalkBans :many
SELECT b.user_id, u.username, u.display_name, count(*) OVER () AS total
FROM talk_bans b JOIN users u ON u.id = b.user_id
WHERE b.room_id = @room_id
ORDER BY lower(coalesce(nullif(u.display_name, ''), u.username)), b.user_id OFFSET @off LIMIT @lim;
