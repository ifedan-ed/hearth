-- Administration > Talk > Chats (internal/talk admin.go): group chats by
-- name with their owner, a chat made for someone, an owner changed.

-- Group chats whose names hold q, with their owner (the first by id when
-- there are several; none when the owner left). An admin's screen only.
-- name: TalkAdminRoomsNamed :many
SELECT r.id, r.name, r.members, r.standard,
       coalesce(o.user_id, 0)::bigint AS owner_id, coalesce(u.username, '')::text AS owner_username,
       coalesce(u.display_name, '')::text AS owner_display_name
FROM talk_rooms r
LEFT JOIN LATERAL (SELECT m.user_id FROM talk_members m WHERE m.room_id = r.id AND m.role = 'owner' ORDER BY m.user_id LIMIT 1) o ON true
LEFT JOIN users u ON u.id = o.user_id
WHERE r.kind = 'group' AND r.name ILIKE '%' || @q::text || '%'
ORDER BY lower(r.name), r.id LIMIT @lim;

-- The most recently used group chats, as TalkAdminRoomsNamed.
-- name: TalkAdminRoomsRecent :many
SELECT r.id, r.name, r.members, r.standard,
       coalesce(o.user_id, 0)::bigint AS owner_id, coalesce(u.username, '')::text AS owner_username,
       coalesce(u.display_name, '')::text AS owner_display_name
FROM talk_rooms r
LEFT JOIN LATERAL (SELECT m.user_id FROM talk_members m WHERE m.room_id = r.id AND m.role = 'owner' ORDER BY m.user_id LIMIT 1) o ON true
LEFT JOIN users u ON u.id = o.user_id
WHERE r.kind = 'group'
ORDER BY r.last_at DESC, r.id LIMIT @lim;

-- The room's owners now (one, but a room may have none: its owner left).
-- name: TalkOwners :many
SELECT user_id FROM talk_members WHERE room_id = $1 AND role = 'owner' ORDER BY user_id;

-- The one owner of the room becomes user_id, a member already; whoever
-- owned it is a member.
-- name: TalkSetOwner :execrows
UPDATE talk_members SET role = CASE WHEN user_id = @user_id THEN 'owner' ELSE 'member' END
WHERE room_id = @room_id AND (role = 'owner' OR user_id = @user_id);
