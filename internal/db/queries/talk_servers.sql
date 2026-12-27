-- Talk between servers (internal/talk far.go, servers.go; migration 00298).

-- A person of another server, by their address with an @ before it.
-- name: TalkFarPerson :one
SELECT u.id, u.username, u.display_name, p.server, p.account FROM users u JOIN talk_far_people p ON p.user_id = u.id
WHERE lower(u.username) = lower(@username::text) AND u.kind = 'remote';

-- The same by id.
-- name: TalkFarPersonByID :one
SELECT u.id, u.username, u.display_name, p.server, p.account FROM users u JOIN talk_far_people p ON p.user_id = u.id
WHERE u.id = $1 AND u.kind = 'remote';

-- name: TalkAddFarPerson :one
WITH u AS (
    INSERT INTO users (username, password_hash, kind, webauthn_handle, disabled_at)
    VALUES (@username, @password_hash, 'remote', @handle, now()) RETURNING id
)
INSERT INTO talk_far_people (user_id, server) SELECT u.id, @server FROM u RETURNING user_id;

-- What their server says of them: the name shown, and the account.
-- name: TalkKnowFarPerson :exec
WITH u AS (UPDATE users SET display_name = left(@display_name::text, 128), updated_at = now() WHERE id = @id AND kind = 'remote' AND display_name <> left(@display_name::text, 128))
UPDATE talk_far_people SET account = @account WHERE user_id = @id AND account <> @account;

-- name: TalkNameFarPerson :exec
UPDATE users SET display_name = left(@display_name::text, 128), updated_at = now() WHERE id = @id AND kind = 'remote';

-- The address is somebody else's now: the person it was keeps their row,
-- for what they wrote, under a name no address is, is nobody's contact and
-- in no group.
-- name: TalkRetireFarPerson :exec
WITH f AS (
    DELETE FROM talk_followers f USING talk_members m, talk_rooms r
    WHERE m.user_id = @id AND r.id = m.room_id AND r.kind = 'direct' AND f.room_id = r.id
), c AS (
    DELETE FROM talk_contacts WHERE far_id = @id
), g AS (
    DELETE FROM talk_members m USING talk_rooms r WHERE m.user_id = @id AND r.id = m.room_id AND r.kind = 'group' RETURNING m.room_id
), n AS (
    UPDATE talk_rooms r SET members = r.members - 1, rev = r.rev + (r.host = '')::int FROM g WHERE r.id = g.room_id
)
UPDATE users u SET username = u.username || '#' || u.id::text WHERE u.id = @id AND u.kind = 'remote';

-- name: TalkContact :one
SELECT * FROM talk_contacts WHERE user_id = $1 AND far_id = $2;

-- Held to the end of the transaction, so two that would change it go one
-- after the other.
-- name: TalkContactForUpdate :one
SELECT * FROM talk_contacts WHERE user_id = $1 AND far_id = $2 FOR UPDATE;

-- name: TalkAddContact :execrows
INSERT INTO talk_contacts (user_id, far_id, state, room) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: TalkSetContact :exec
UPDATE talk_contacts SET state = @state, room = @room, told = @told WHERE user_id = @user_id AND far_id = @far_id;

-- name: TalkContactTold :exec
UPDATE talk_contacts SET told = true WHERE user_id = $1 AND far_id = $2;

-- name: TalkDeleteContact :exec
DELETE FROM talk_contacts WHERE user_id = $1 AND far_id = $2;

-- Who of other servers asked to chat with the person and waits.
-- name: TalkAsking :many
SELECT c.far_id, u.username, u.display_name, c.created_at FROM talk_contacts c JOIN users u ON u.id = c.far_id
WHERE c.user_id = $1 AND c.state = 'waiting' ORDER BY c.created_at DESC LIMIT 100;

-- Acceptances the other server has not heard of yet.
-- name: TalkUntold :many
SELECT user_id, far_id FROM talk_contacts WHERE NOT told LIMIT 500;

-- name: TalkCreateFarDirect :one
INSERT INTO talk_rooms (kind, direct_key, created_by, members, standard, rotate, far, host, host_room)
VALUES ('direct', @direct_key, @created_by, 2, true, false, true, @host, @host_room) RETURNING id;

-- A chat numbered on another server, by its number there.
-- name: TalkRoomByHost :one
SELECT * FROM talk_rooms WHERE host = $1 AND host_room = $2;

-- A direct chat given up for the one the other person started at the same
-- moment (far.go).
-- name: TalkDropDirect :exec
DELETE FROM talk_rooms WHERE id = $1 AND kind = 'direct' AND far;

-- A chat with people of other servers, as a person's send needs it: where
-- it is numbered and how far it goes; for a direct one, the other person
-- and how the two stand (a group's people were all asked before).
-- name: TalkFarChat :one
SELECT r.kind, r.host, r.host_room, r.last_seq, coalesce(u.id, 0)::bigint AS far_id,
       (CASE WHEN r.kind = 'group' THEN 'accepted' ELSE coalesce(c.state, '') END)::text AS state, coalesce(c.told, true)::boolean AS told
FROM talk_rooms r JOIN talk_members me ON me.room_id = r.id AND me.user_id = @user_id
LEFT JOIN talk_members o ON r.kind = 'direct' AND o.room_id = r.id AND o.user_id <> @user_id
LEFT JOIN users u ON u.id = o.user_id
LEFT JOIN talk_contacts c ON c.user_id = @user_id AND c.far_id = u.id
WHERE r.id = @room_id AND r.kind IN ('direct', 'group') AND r.far;

-- Everyone in a chat with whom servers name them by.
-- name: TalkFarMembers :many
SELECT m.user_id, m.role, m.read_seq, u.username, u.display_name, u.kind FROM talk_members m JOIN users u ON u.id = m.user_id WHERE m.room_id = $1;

-- The same for people who wrote in a chat, in it (member) or not any more.
-- name: TalkFarWriters :many
SELECT u.id AS user_id, u.username, u.display_name, u.kind, coalesce(m.read_seq, 0)::bigint AS read_seq, (m.user_id IS NOT NULL)::boolean AS member
FROM users u LEFT JOIN talk_members m ON m.room_id = @room_id AND m.user_id = u.id WHERE u.id = ANY(@ids::bigint[]);

-- Those of the given people who are of other servers and chat with the
-- person: whom they may put in a group.
-- name: TalkFarContacts :many
SELECT u.id, u.username, p.server FROM talk_contacts c JOIN users u ON u.id = c.far_id JOIN talk_far_people p ON p.user_id = u.id
WHERE c.user_id = @user_id AND c.state = 'accepted' AND c.far_id = ANY(@ids::bigint[]);

-- The people of a server in a chat.
-- name: TalkFarMembersOf :many
SELECT m.user_id FROM talk_members m JOIN talk_far_people p ON p.user_id = m.user_id WHERE m.room_id = @room_id AND p.server = @server;

-- The next change of a group, said to a server before it is made.
-- name: TalkNextRev :one
UPDATE talk_rooms SET rev = rev + 1 WHERE id = $1 RETURNING rev;

-- name: TalkSetFar :exec
UPDATE talk_rooms SET far = true WHERE id = $1;

-- Nobody of another server is left in a group numbered here.
-- name: TalkNotFar :exec
UPDATE talk_rooms r SET far = false WHERE r.id = $1 AND r.kind = 'group' AND r.host = '' AND NOT EXISTS (SELECT 1 FROM talk_followers f WHERE f.room_id = r.id);

-- A group another server numbers.
-- name: TalkCreateFarGroup :one
INSERT INTO talk_rooms (kind, name, members, standard, rotate, far, host, host_room)
VALUES ('group', @name, 0, true, false, true, @host, @host_room) RETURNING id;

-- name: TalkHasRev :exec
UPDATE talk_rooms SET rev = greatest(rev, @rev) WHERE id = @id AND host <> '';

-- name: TalkMemberRoleSet :exec
UPDATE talk_members SET role = @role WHERE room_id = @room_id AND user_id = @user_id AND role <> @role;

-- An attachment of a chat another server numbers, by its number there.
-- name: TalkFarAttachment :one
INSERT INTO talk_attachments (room_id, host_id, data) VALUES (@room_id, @host_id, '')
ON CONFLICT (room_id, host_id) WHERE host_id <> 0 DO UPDATE SET host_id = EXCLUDED.host_id RETURNING id;

-- name: TalkAttachmentHost :one
SELECT host_id FROM talk_attachments WHERE id = $1 AND room_id = $2;

-- name: TalkFillAttachment :exec
UPDATE talk_attachments SET data = @data WHERE id = @id AND data = '';

-- name: TalkAddGone :exec
INSERT INTO talk_gone (server, room) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: TalkGone :many
SELECT server, room FROM talk_gone WHERE next_at <= now() ORDER BY server, next_at LIMIT 500;

-- name: TalkDropGone :exec
DELETE FROM talk_gone WHERE server = $1 AND room = $2;

-- name: TalkGoneAway :exec
UPDATE talk_gone SET tries = tries + 1, next_at = now() + make_interval(secs => least(900, 10 * power(2, least(tries, 7))))
WHERE server = $1 AND room = $2;

-- name: TalkAddFollower :exec
INSERT INTO talk_followers (room_id, server) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: TalkFollower :one
SELECT * FROM talk_followers WHERE room_id = $1 AND server = $2;

-- name: TalkFollowers :many
SELECT * FROM talk_followers WHERE room_id = $1;

-- name: TalkDropFollower :exec
DELETE FROM talk_followers WHERE room_id = $1 AND server = $2;

-- How far a server says it has the chat; it answered, so nothing is
-- waited for.
-- name: TalkFollowerHas :exec
UPDATE talk_followers SET sent_seq = @seq, sent_rev = @rev, tries = 0, next_at = now() WHERE room_id = @room_id AND server = @server;

-- Tried again after 10 seconds, doubling to a quarter of an hour.
-- name: TalkFollowerAway :exec
UPDATE talk_followers SET tries = tries + 1, next_at = now() + make_interval(secs => least(900, 10 * power(2, least(tries, 7))))
WHERE room_id = $1 AND server = $2;

-- The chats a server has not all of, and may be tried now.
-- name: TalkFollowersBehind :many
SELECT f.room_id, f.server FROM talk_followers f JOIN talk_rooms r ON r.id = f.room_id
WHERE f.next_at <= now() AND (f.sent_seq < r.last_seq OR r.kind = 'group' AND f.sent_rev < r.rev) ORDER BY f.server, f.next_at LIMIT 500;

-- A message of a chat another server numbers that is about one this server
-- has no more (everyone here deleted the chat): only its number is kept.
-- name: TalkPassOver :exec
UPDATE talk_rooms SET last_seq = @seq WHERE id = @id AND host <> '' AND last_seq < @seq;

-- What a server lacks of a chat, in order.
-- name: TalkMessagesFor :many
SELECT seq, num, sender_id, client_id, kind, ref, body, created_at FROM talk_messages WHERE room_id = $1 AND seq > $2 ORDER BY seq LIMIT $3;

-- The messages the person wrote in a chat, to send them in another.
-- name: TalkOwnWritten :many
SELECT m.client_id, m.body FROM talk_messages m WHERE m.room_id = $1 AND m.sender_id = $2 AND m.kind = 1 AND m.ref = 0
  AND NOT EXISTS (SELECT 1 FROM talk_messages d WHERE d.room_id = m.room_id AND d.ref = m.seq AND d.kind = 3) ORDER BY m.seq;
