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
    UPDATE talk_rooms r SET members = r.members - 1, rev = r.rev + (r.host = '')::int, rotate = (r.rotate OR NOT r.standard) FROM g WHERE r.id = g.room_id
), k AS (
    DELETE FROM talk_key_requests WHERE user_id = @id
)
UPDATE users u SET username = u.username || '#' || u.id::text WHERE u.id = @id AND u.kind = 'remote';

-- name: TalkContact :one
SELECT * FROM talk_contacts WHERE user_id = $1 AND far_id = $2;

-- Held to the end of the transaction, so two that would change it go one
-- after the other.
-- name: TalkContactForUpdate :one
SELECT * FROM talk_contacts WHERE user_id = $1 AND far_id = $2 FOR UPDATE;

-- name: TalkAddContact :execrows
INSERT INTO talk_contacts (user_id, far_id, state, room, sealed) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING;

-- name: TalkSetContact :exec
UPDATE talk_contacts SET state = @state, room = @room, told = @told, sealed = @sealed WHERE user_id = @user_id AND far_id = @far_id;

-- name: TalkContactTold :exec
UPDATE talk_contacts SET told = true WHERE user_id = $1 AND far_id = $2;

-- name: TalkDeleteContact :exec
DELETE FROM talk_contacts WHERE user_id = $1 AND far_id = $2;

-- Who of other servers asked to chat with the person and waits.
-- name: TalkAsking :many
SELECT c.far_id, u.username, u.display_name, c.created_at, c.sealed FROM talk_contacts c JOIN users u ON u.id = c.far_id
WHERE c.user_id = $1 AND c.state = 'waiting' ORDER BY c.created_at DESC LIMIT 100;

-- Acceptances the other server has not heard of yet.
-- name: TalkUntold :many
SELECT user_id, far_id FROM talk_contacts WHERE NOT told LIMIT 500;

-- name: TalkCreateFarDirect :one
INSERT INTO talk_rooms (kind, direct_key, created_by, members, standard, rotate, far, host, host_room)
VALUES ('direct', @direct_key, @created_by, 2, @standard, NOT @standard::boolean, true, @host, @host_room) RETURNING id;

-- A chat numbered on another server, by its number there.
-- name: TalkRoomByHost :one
SELECT * FROM talk_rooms WHERE host = $1 AND host_room = $2;

-- A direct chat given up for the one the other person started at the same
-- moment (far.go).
-- name: TalkDropDirect :exec
DELETE FROM talk_rooms WHERE id = $1 AND kind = 'direct' AND far;

-- One about to go lets go of its people's key first, so that the chat that
-- stays can have it, and take the files, before this one is dropped. The
-- copy of a chat its host has lost is not dropped: it stays to be read, and
-- takes no more messages (TalkFarChat, TalkRoomList).
-- name: TalkGiveUpDirect :exec
UPDATE talk_rooms SET direct_key = 'gone:' || id WHERE id = $1 AND kind = 'direct' AND far;

-- name: TalkMoveAttachments :exec
UPDATE talk_attachments SET room_id = @to_room WHERE room_id = @from_room AND host_id = 0;

-- Whether somebody has written in a chat.
-- name: TalkWroteIn :one
SELECT EXISTS (SELECT 1 FROM talk_messages WHERE room_id = $1 AND sender_id = $2);

-- A chat with people of other servers, as a person's send needs it: where
-- it is numbered and how far it goes; for a direct one, the other person
-- and how the two stand (a group's people were all asked before).
-- name: TalkFarChat :one
SELECT r.kind, r.standard, r.gen, r.host, r.host_room, r.calls_url, r.last_seq, coalesce(u.id, 0)::bigint AS far_id,
       (CASE WHEN r.kind = 'group' THEN 'accepted' WHEN r.direct_key LIKE 'gone:%' THEN 'refused' ELSE coalesce(c.state, '') END)::text AS state, coalesce(c.told, true)::boolean AS told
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

-- The groups numbered here with people of other servers that somebody is
-- in: a change of theirs is told to those servers.
-- name: TalkFarGroupsOf :many
UPDATE talk_rooms r SET rev = r.rev + 1 FROM talk_members m
WHERE m.room_id = r.id AND m.user_id = $1 AND r.kind = 'group' AND r.far AND r.host = '' RETURNING r.id;

-- name: TalkSetFar :exec
UPDATE talk_rooms SET far = true WHERE id = $1;

-- Nobody of another server is left in a group numbered here. An Encrypted
-- one stays as it is: its messages are sealed for a chat between servers.
-- name: TalkNotFar :exec
UPDATE talk_rooms r SET far = false WHERE r.id = $1 AND r.kind = 'group' AND r.standard AND r.host = '' AND NOT EXISTS (SELECT 1 FROM talk_followers f WHERE f.room_id = r.id);

-- A group another server numbers.
-- name: TalkCreateFarGroup :one
INSERT INTO talk_rooms (kind, name, members, standard, rotate, far, host, host_room)
VALUES ('group', @name, 0, @standard, NOT @standard::boolean, true, @host, @host_room) RETURNING id;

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

-- An attachment from before the chat was accepted, now on its host.
-- name: TalkAttachmentSent :exec
UPDATE talk_attachments SET host_id = @host_id WHERE id = @id AND room_id = @room_id AND host_id = 0;

-- name: TalkFillAttachment :exec
UPDATE talk_attachments a SET data = @data, expires_at = (
    SELECT now() + interval '1 day' FROM talk_rooms r WHERE r.id = a.room_id AND (r.expire_secs > 0 OR r.expired > 0 OR EXISTS (
        SELECT 1 FROM talk_messages m WHERE m.room_id = r.id AND m.expires_at IS NOT NULL)))
WHERE a.id = @id AND a.data = '';

-- name: TalkAddGone :exec
INSERT INTO talk_gone (server, room) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: TalkGone :many
SELECT server, room FROM talk_gone WHERE next_at <= now() ORDER BY row_number() OVER (PARTITION BY server ORDER BY next_at), server LIMIT 500;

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
SELECT * FROM talk_followers WHERE room_id = $1 ORDER BY sent_rev DESC, server;

-- name: TalkDropFollower :exec
DELETE FROM talk_followers WHERE room_id = $1 AND server = $2;

-- How far a server says it has the chat; it answered, so nothing is
-- waited for.
-- name: TalkFollowerHas :exec
UPDATE talk_followers SET sent_seq = @seq, sent_rev = @rev, sent_gen = @gen, sent_keys = @keys, tries = 0, next_at = now() WHERE room_id = @room_id AND server = @server;

-- Tried again after 10 seconds, doubling to two minutes. No longer: that is
-- how long everything may wait once the server is back, and one that is away
-- costs one request a round, however many chats wait for it (bringAll).
-- name: TalkFollowerAway :exec
UPDATE talk_followers SET tries = tries + 1, next_at = now() + make_interval(secs => least(120, 10 * power(2, least(tries, 4))))
WHERE room_id = $1 AND server = $2;

-- The chats a server has not all of, and may be tried now: the one waiting
-- longest of each server first, so that a server that is away with many
-- does not keep the others' out.
-- name: TalkFollowersBehind :many
SELECT f.room_id, f.server FROM talk_followers f JOIN talk_rooms r ON r.id = f.room_id
WHERE f.next_at <= now() AND (f.sent_seq < r.last_seq OR r.kind = 'group' AND f.sent_rev < r.rev OR r.far AND NOT r.standard AND (f.sent_gen < r.gen
    OR EXISTS (SELECT 1 FROM talk_members m JOIN talk_far_people p ON p.user_id = m.user_id AND p.server = f.server
               JOIN talk_room_keys k ON k.user_id = m.user_id AND k.n > f.sent_keys AND k.room_id = f.room_id WHERE m.room_id = f.room_id)))
ORDER BY row_number() OVER (PARTITION BY f.server ORDER BY f.next_at), f.server LIMIT 500;

-- A message of a chat another server numbers that is about one this server
-- has no more (everyone here deleted the chat): only its number is kept.
-- name: TalkPassOver :exec
UPDATE talk_rooms SET last_seq = @seq WHERE id = @id AND host <> '' AND last_seq < @seq;

-- What a server lacks of a chat, in order.
-- name: TalkMessagesFor :many
SELECT m.seq, m.num, m.sender_id, m.client_id, m.kind, m.ref, m.body, m.created_at, m.expires_at, coalesce(d.kind, '')::text AS media
FROM talk_messages m LEFT JOIN talk_media d ON d.room_id = m.room_id AND d.seq = m.seq WHERE m.room_id = $1 AND m.seq > $2 ORDER BY m.seq LIMIT $3;

-- The messages the person wrote in a chat, to send them in another.
-- name: TalkOwnWritten :many
SELECT m.client_id, m.body, coalesce((SELECT e.body FROM talk_messages e WHERE e.room_id = m.room_id AND e.ref = m.seq AND e.kind = 2
    AND e.sender_id = m.sender_id ORDER BY e.seq DESC LIMIT 1), ''::bytea)::bytea AS edited
FROM talk_messages m WHERE m.room_id = $1 AND m.sender_id = $2 AND m.kind = 1
  AND NOT EXISTS (SELECT 1 FROM talk_messages d WHERE d.room_id = m.room_id AND d.ref = m.seq AND d.kind = 3) ORDER BY m.seq;

-- Encrypted chats between servers (internal/talk farkeys.go; migration 00301).

-- What a person's sealed messages in a room are to name: the chat, by its
-- host, and the person's number there (0: not known yet).
-- name: TalkSeat :one
SELECT r.standard, r.far, r.host, r.host_room,
       (CASE WHEN r.host = '' THEN m.user_id ELSE coalesce((SELECT n.number FROM talk_numbers n WHERE n.room_id = r.id AND n.user_id = m.user_id), 0) END)::bigint AS number
FROM talk_rooms r JOIN talk_members m ON m.room_id = r.id AND m.user_id = @user_id WHERE r.id = @room_id;

-- The numbers of people in chats, given as two arrays.
-- name: TalkNumbers :many
SELECT r.id AS room_id, w.user_id::bigint AS user_id, (CASE WHEN r.host = '' THEN w.user_id ELSE coalesce(n.number, 0) END)::bigint AS number
FROM (SELECT unnest(@rooms::bigint[]) AS room_id, unnest(@users::bigint[]) AS user_id) w JOIN talk_rooms r ON r.id = w.room_id
LEFT JOIN talk_numbers n ON n.room_id = w.room_id AND n.user_id = w.user_id;

-- name: TalkKeepNumber :exec
INSERT INTO talk_numbers (room_id, number, user_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- Whose a number is in a chat.
-- name: TalkNumbered :one
SELECT user_id FROM talk_numbers WHERE room_id = $1 AND number = $2;

-- A public identity of somebody of another server; the first one of a
-- generation stays.
-- name: TalkKnowIdentity :exec
INSERT INTO talk_identities (user_id, pgen, public_bundle, fingerprint, sealed_identity) VALUES ($1, $2, $3, $4, '') ON CONFLICT DO NOTHING;

-- The generation they use now. What they show others is for their own server.
-- name: TalkKnowAccount :exec
INSERT INTO talk_accounts (user_id, pgen, show_online, show_last_seen, show_typing) VALUES ($1, $2, false, false, false)
ON CONFLICT (user_id) DO UPDATE SET pgen = greatest(talk_accounts.pgen, EXCLUDED.pgen);

-- Their keys are known now: the chats numbered here in which they lack the
-- room's ask for them (as TalkRequestKeys).
-- name: TalkRequestFarKeys :many
INSERT INTO talk_key_requests (room_id, user_id)
SELECT r.id, $1 FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id
WHERE m.user_id = $1 AND r.gen > 0 AND r.host = ''
  AND NOT EXISTS (SELECT 1 FROM talk_room_keys k WHERE k.room_id = r.id AND k.gen = r.gen AND k.user_id = $1)
ON CONFLICT DO NOTHING
RETURNING room_id;

-- People of other servers whose keys are not known: of those given.
-- name: TalkKeyless :many
SELECT u.username, p.server FROM talk_far_people p JOIN users u ON u.id = p.user_id
WHERE p.user_id = ANY(@ids::bigint[]) AND NOT EXISTS (SELECT 1 FROM talk_accounts a WHERE a.user_id = p.user_id);

-- And of all in Encrypted chats that were accepted, or of one (room, 0: all).
-- name: TalkKeylessIn :many
SELECT DISTINCT p.server, u.username FROM talk_rooms r JOIN talk_members m ON m.room_id = r.id
JOIN talk_far_people p ON p.user_id = m.user_id JOIN users u ON u.id = m.user_id
WHERE r.far AND NOT r.standard AND (@room::bigint = 0 OR r.id = @room::bigint)
  AND (r.kind = 'group' OR EXISTS (SELECT 1 FROM talk_contacts c WHERE c.far_id = m.user_id AND c.state = 'accepted'))
  AND NOT EXISTS (SELECT 1 FROM talk_accounts a WHERE a.user_id = m.user_id)
ORDER BY p.server LIMIT 1000;

-- The public identities of people here, for a server that has somebody in a
-- chat with them.
-- name: TalkKeysFor :many
SELECT u.username, u.display_name, u.webauthn_handle, i.pgen, i.public_bundle, u.id
FROM users u JOIN talk_identities i ON i.user_id = u.id
WHERE lower(u.username) = ANY(@names::text[]) AND u.kind <> 'remote'
  AND EXISTS (SELECT 1 FROM talk_members me JOIN talk_rooms r ON r.id = me.room_id AND r.far
              JOIN talk_members o ON o.room_id = me.room_id JOIN talk_far_people p ON p.user_id = o.user_id AND p.server = @server
              WHERE me.user_id = u.id)
ORDER BY u.id, i.pgen;

-- The generations of a chat after one.
-- name: TalkGenerationsAfter :many
SELECT gen, creator_id, creator_pgen, commitment, signature FROM talk_generations WHERE room_id = $1 AND gen > $2 ORDER BY gen LIMIT $3;

-- name: TalkGenerationAt :one
SELECT commitment, signature FROM talk_generations WHERE room_id = $1 AND gen = $2;

-- The wraps added after n for a server's people who are in a chat.
-- name: TalkRoomKeysFor :many
SELECT k.gen, k.wrap, k.n, u.username FROM talk_members m JOIN talk_far_people p ON p.user_id = m.user_id AND p.server = @server
JOIN talk_room_keys k ON k.user_id = m.user_id AND k.room_id = m.room_id JOIN users u ON u.id = m.user_id
WHERE m.room_id = @room_id AND k.n > @n ORDER BY k.n LIMIT @lim;

-- The generation of the last message of a chat.
-- name: TalkLastGen :one
SELECT gen FROM talk_messages WHERE room_id = $1 ORDER BY seq DESC LIMIT 1;

-- Copies of other servers' Encrypted chats in which somebody here has no
-- number yet, with one of them.
-- name: TalkNumberless :many
SELECT DISTINCT ON (r.id) r.id, m.user_id FROM talk_rooms r JOIN talk_members m ON m.room_id = r.id JOIN users u ON u.id = m.user_id AND u.kind <> 'remote'
WHERE r.far AND NOT r.standard AND r.host <> '' AND NOT EXISTS (SELECT 1 FROM talk_numbers n WHERE n.room_id = r.id AND n.user_id = m.user_id)
ORDER BY r.id LIMIT 500;

-- The person's Encrypted chats between servers: what an app that cannot
-- read them is not told of.
-- name: TalkBetween :many
SELECT r.id FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id WHERE m.user_id = $1 AND r.far AND NOT r.standard;

-- An attachment by the number the chat's host has for it.
-- name: TalkAttachmentThere :one
SELECT id, data FROM talk_attachments WHERE room_id = $1 AND host_id = $2 AND host_id <> 0;
