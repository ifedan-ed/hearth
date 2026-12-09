-- Talk (internal/talk). Every query on a path that runs per message or per
-- opening of Talk is an index lookup by room and sequence, or by person
-- (docs/performance.md, "Talk").

-- name: TalkAccount :one
SELECT a.user_id, a.pgen, a.unlock_sealed, a.unlock_needs_two_factor, a.show_online, a.show_last_seen, a.show_typing,
       i.public_bundle, i.fingerprint
FROM talk_accounts a JOIN talk_identities i ON i.user_id = a.user_id AND i.pgen = a.pgen
WHERE a.user_id = $1;

-- name: TalkOwnIdentities :many
SELECT pgen, public_bundle, sealed_identity FROM talk_identities WHERE user_id = $1 ORDER BY pgen;

-- name: TalkInsertIdentity :exec
INSERT INTO talk_identities (user_id, pgen, public_bundle, fingerprint, sealed_identity) VALUES ($1, $2, $3, $4, $5);

-- name: TalkInsertAccount :exec
INSERT INTO talk_accounts (user_id, pgen, unlock_sealed) VALUES ($1, $2, $3);

-- name: TalkSetSwitches :exec
UPDATE talk_accounts SET show_online = $2, show_last_seen = $3, show_typing = $4, unlock_needs_two_factor = $5, updated_at = now()
WHERE user_id = $1;

-- Current public keys of people, by id (wrapping for them).
-- name: TalkPublicKeys :many
SELECT a.user_id, a.pgen, i.public_bundle, i.fingerprint
FROM talk_accounts a JOIN talk_identities i ON i.user_id = a.user_id AND i.pgen = a.pgen
WHERE a.user_id = ANY(@ids::bigint[]);

-- The signing keys of the given (user, pgen) pairs, given as two arrays.
-- name: TalkSigners :many
SELECT i.user_id, i.pgen, i.public_bundle, i.fingerprint
FROM talk_identities i
WHERE (i.user_id, i.pgen) IN (SELECT unnest(@users::bigint[]), unnest(@pgens::integer[]));

-- The sender's identity for checking a message, and whether they are a
-- member: one statement in front of the send.
-- name: TalkSenderKey :one
SELECT a.pgen, i.public_bundle FROM talk_accounts a
JOIN talk_identities i ON i.user_id = a.user_id AND i.pgen = a.pgen
WHERE a.user_id = $1;

-- name: TalkMemberRole :one
SELECT role FROM talk_members WHERE room_id = $1 AND user_id = $2;

-- A Standard room is made with nothing to rotate: it has no keys.
-- name: TalkCreateRoom :one
INSERT INTO talk_rooms (kind, name, direct_key, created_by, members, standard, rotate) VALUES ($1, $2, $3, $4, $5, @standard, NOT @standard::boolean) RETURNING *;

-- A file's room, locked while someone joins it.
-- name: TalkFileRoom :one
SELECT id, name, gen FROM talk_rooms WHERE file_id = $1 FOR UPDATE;

-- name: TalkCreateFileRoom :one
INSERT INTO talk_rooms (kind, name, file_id, created_by, members) VALUES ('file', $1, $2, $3, 1)
ON CONFLICT (file_id) DO NOTHING RETURNING id;

-- A room by its key: the person's Note to self ('self:<id>').
-- name: TalkKeyedRoom :one
SELECT id FROM talk_rooms WHERE direct_key = $1;

-- A pair's direct rooms, at most one of each kind (low and high: the
-- pair's ids as text, lower first). Reaches talk_rooms_direct_pair_kind,
-- whose expressions and condition these are (migration 00217).
-- name: TalkDirectRooms :many
SELECT id, standard FROM talk_rooms
WHERE kind = 'direct' AND split_part(direct_key, ':', 1) = @low::text AND split_part(direct_key, ':', 2) = @high::text;

-- name: TalkAddMember :exec
INSERT INTO talk_members (room_id, user_id, role, read_seq) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: TalkCountMembers :exec
UPDATE talk_rooms SET members = (SELECT count(*) FROM talk_members WHERE room_id = $1) WHERE id = $1;

-- name: TalkRemoveMember :execrows
DELETE FROM talk_members WHERE room_id = $1 AND user_id = $2;

-- A member left or was removed: the next sender makes a new generation.
-- A Standard room has no keys, so nothing moves on.
-- name: TalkMarkRotate :exec
UPDATE talk_rooms SET rotate = true WHERE id = $1 AND NOT standard;

-- name: TalkRoom :one
SELECT * FROM talk_rooms WHERE id = $1;

-- name: TalkRoomForUpdate :one
SELECT * FROM talk_rooms WHERE id = $1 FOR UPDATE;

-- name: TalkSetCopilot :exec
UPDATE talk_rooms SET copilot = $2 WHERE id = $1;

-- name: TalkRoomCopilot :one
SELECT copilot FROM talk_rooms WHERE id = $1;

-- name: TalkRenameRoom :exec
UPDATE talk_rooms SET name = $2 WHERE id = $1;

-- name: TalkMemberIDs :many
SELECT user_id FROM talk_members WHERE room_id = $1;

-- Members with a Talk identity, and the key they have now: who a new
-- generation is wrapped for.
-- name: TalkMemberKeys :many
SELECT m.user_id, a.pgen, i.fingerprint FROM talk_members m
JOIN talk_accounts a ON a.user_id = m.user_id
JOIN talk_identities i ON i.user_id = a.user_id AND i.pgen = a.pgen
WHERE m.room_id = $1;

-- name: TalkMembers :many
SELECT m.user_id, m.role, m.read_seq, u.username, u.display_name, u.kind,
       (a.user_id IS NOT NULL)::boolean AS has_keys
FROM talk_members m JOIN users u ON u.id = m.user_id
LEFT JOIN talk_accounts a ON a.user_id = m.user_id
WHERE m.room_id = $1 ORDER BY lower(coalesce(nullif(u.display_name, ''), u.username)) LIMIT $2;

-- name: TalkInsertGeneration :exec
INSERT INTO talk_generations (room_id, gen, creator_id, creator_pgen, commitment, signature) VALUES ($1, $2, $3, $4, $5, $6);

-- name: TalkSetGeneration :exec
UPDATE talk_rooms SET gen = $2, rotate = false WHERE id = $1;

-- A wrap once given is never replaced (another member cannot spoil it).
-- name: TalkInsertRoomKey :exec
INSERT INTO talk_room_keys (room_id, gen, user_id, wrap) VALUES ($1, $2, $3, $4)
ON CONFLICT (room_id, gen, user_id) DO NOTHING;

-- name: TalkGenerations :many
SELECT gen, creator_id, creator_pgen, commitment, signature FROM talk_generations WHERE room_id = $1 ORDER BY gen;

-- The person's wraps added after n, with their generations: what a device
-- lacks, in one statement whatever the number of rooms.
-- name: TalkRoomKeysAfter :many
SELECT k.room_id, k.gen, k.wrap, k.n, g.creator_id, g.creator_pgen, g.commitment, g.signature
FROM talk_room_keys k JOIN talk_generations g ON g.room_id = k.room_id AND g.gen = k.gen
WHERE k.user_id = $1 AND k.n > $2 ORDER BY k.n;

-- A message already stored under this client id (a resend).
-- name: TalkMessageByClient :one
SELECT seq, created_at FROM talk_messages WHERE room_id = $1 AND sender_id = $2 AND client_id = $3;

-- Sending: the next sequence number and the message in one statement,
-- only while the sender is a member and the generation is the room's
-- current one; the sender's read point moves to it (what one writes, one
-- has read). Only a written message (kind 1) in the chat itself counts
-- towards unread (msgs, num) and moves the room up the list (last_at): a
-- reaction does neither, and nor does a reply in a thread (kind 1 whose
-- ref names its root, a written message of the chat). A reply counts in
-- its thread (talk_threads.replies) instead: its writer is in the thread
-- and has read it, its root's writer is in it from the first reply.
-- Gives the members to deliver to and, for a reply, the thread's replies
-- and who is in it. No row: not a member, the generation is not current,
-- the room is of the other kind (standard: a Standard room's message in
-- the clear, else a sealed one), the root is not a message of the chat,
-- or an edit (kind 2) or a deletion (3) names a message that is not the
-- sender's own: checked here, in the statement that stores it, so no
-- member can change or take away what another wrote (a room's owner
-- neither; the header's kind, ref and sender are readable in both kinds
-- of room).
-- system: the server writes it (a bot, the Copilot, a guest), only in a
-- Standard room (internal/talk checks), so the sender is no member; words
-- is a Standard room's message for the search (NULL otherwise).
-- name: TalkSend :one
WITH r AS (
    UPDATE talk_rooms tr SET last_seq = tr.last_seq + 1, msgs = tr.msgs + (@kind::smallint = 1 AND @ref::bigint = 0)::int,
        last_at = CASE WHEN @kind::smallint = 1 AND @ref::bigint = 0 THEN now() ELSE tr.last_at END
    WHERE tr.id = @room_id AND tr.gen = @gen AND NOT tr.rotate AND tr.standard = @standard::boolean
      AND (@system::boolean OR EXISTS (SELECT 1 FROM talk_members em WHERE em.room_id = @room_id AND em.user_id = @sender_id))
      AND (@kind::smallint <> 1 OR @ref::bigint = 0 OR EXISTS (
          SELECT 1 FROM talk_messages rt WHERE rt.room_id = @room_id AND rt.seq = @ref::bigint AND rt.kind = 1 AND rt.ref = 0))
      AND (@kind::smallint NOT IN (2, 3) OR EXISTS (
          SELECT 1 FROM talk_messages own WHERE own.room_id = @room_id AND own.seq = @ref::bigint AND own.sender_id = @sender_id))
    RETURNING tr.last_seq, tr.msgs
), ins AS (
    INSERT INTO talk_messages (room_id, seq, sender_id, client_id, kind, ref, gen, body, num, words)
    SELECT @room_id, r.last_seq, @sender_id, @client_id, @kind::smallint, @ref::bigint, @gen, @body, r.msgs, sqlc.narg(words)::text FROM r
    RETURNING talk_messages.seq, talk_messages.created_at, talk_messages.num
), rd AS (
    UPDATE talk_members rm SET read_seq = (SELECT ins.seq FROM ins), read_msgs = (SELECT ins.num FROM ins)
    WHERE rm.room_id = @room_id AND rm.user_id = @sender_id AND EXISTS (SELECT 1 FROM ins)
), th AS (
    INSERT INTO talk_threads AS t (room_id, root_seq, replies, last_seq, last_at)
    SELECT @room_id, @ref::bigint, 1, ins.seq, ins.created_at FROM ins WHERE @kind::smallint = 1 AND @ref::bigint > 0
    ON CONFLICT (room_id, root_seq) DO UPDATE SET replies = t.replies + 1, last_seq = EXCLUDED.last_seq, last_at = EXCLUDED.last_at
    RETURNING t.replies
), tw AS (
    INSERT INTO talk_thread_members AS w (room_id, root_seq, user_id, read_replies, notified_replies)
    SELECT @room_id, @ref::bigint, @sender_id, th.replies, th.replies FROM th
    ON CONFLICT (room_id, root_seq, user_id) DO UPDATE SET read_replies = EXCLUDED.read_replies, notified_replies = EXCLUDED.notified_replies
), ta AS (
    INSERT INTO talk_thread_members (room_id, root_seq, user_id)
    SELECT @room_id, @ref::bigint, rt.sender_id FROM th, talk_messages rt
    WHERE rt.room_id = @room_id AND rt.seq = @ref::bigint AND rt.sender_id <> @sender_id
      AND EXISTS (SELECT 1 FROM users u WHERE u.id = rt.sender_id)
    ON CONFLICT DO NOTHING
)
SELECT ins.seq, ins.created_at, (SELECT array_agg(tm.user_id)::bigint[] FROM talk_members tm WHERE tm.room_id = @room_id) AS members,
       coalesce((SELECT th.replies FROM th), 0)::bigint AS replies,
       (SELECT array_agg(f.u)::bigint[] FROM (
           SELECT x.user_id AS u FROM talk_thread_members x WHERE x.room_id = @room_id AND x.root_seq = @ref::bigint AND EXISTS (SELECT 1 FROM th)
           UNION SELECT @sender_id::bigint WHERE EXISTS (SELECT 1 FROM th)
           UNION SELECT rt.sender_id FROM talk_messages rt WHERE rt.room_id = @room_id AND rt.seq = @ref::bigint AND EXISTS (SELECT 1 FROM th)
       ) f) AS following
FROM ins;

-- A page of the chat's messages before a sequence number, newest first
-- (scrolling back): one index range on the primary key. Replies in
-- threads are left out (the thread lists them); a thread's root comes
-- with its replies, last reply and the person's unread in it. The
-- replies shown are those not deleted (a deletion is a kind-3 message of
-- the reply's sender naming it; talk_threads.replies counts every reply
-- ever written, which the unread counts are kept against), counted from
-- talk_messages_ref only for a root that has a thread.
-- name: TalkMessagesBefore :many
SELECT m.seq, m.sender_id, m.kind, m.ref, m.gen, m.body, m.created_at,
       (CASE WHEN t.root_seq IS NULL THEN 0 ELSE (
           SELECT count(*) FROM talk_messages y WHERE y.room_id = m.room_id AND y.ref = m.seq AND y.ref > 0 AND y.kind = 1
             AND NOT EXISTS (SELECT 1 FROM talk_messages d
                             WHERE d.room_id = y.room_id AND d.ref = y.seq AND d.ref > 0 AND d.kind = 3 AND d.sender_id = y.sender_id)
       ) END)::bigint AS replies, t.last_at AS thread_at,
       coalesce(t.replies - tm.read_replies, 0)::bigint AS thread_unread
FROM talk_messages m
LEFT JOIN talk_threads t ON t.room_id = m.room_id AND t.root_seq = m.seq
LEFT JOIN talk_thread_members tm ON tm.room_id = t.room_id AND tm.root_seq = t.root_seq AND tm.user_id = @user_id
WHERE m.room_id = @room_id AND m.seq < @seq AND NOT (m.kind = 1 AND m.ref > 0) ORDER BY m.seq DESC LIMIT @lim;

-- The chat's messages after a sequence number, oldest first (catching
-- up), as TalkMessagesBefore.
-- name: TalkMessagesAfter :many
SELECT m.seq, m.sender_id, m.kind, m.ref, m.gen, m.body, m.created_at,
       (CASE WHEN t.root_seq IS NULL THEN 0 ELSE (
           SELECT count(*) FROM talk_messages y WHERE y.room_id = m.room_id AND y.ref = m.seq AND y.ref > 0 AND y.kind = 1
             AND NOT EXISTS (SELECT 1 FROM talk_messages d
                             WHERE d.room_id = y.room_id AND d.ref = y.seq AND d.ref > 0 AND d.kind = 3 AND d.sender_id = y.sender_id)
       ) END)::bigint AS replies, t.last_at AS thread_at,
       coalesce(t.replies - tm.read_replies, 0)::bigint AS thread_unread
FROM talk_messages m
LEFT JOIN talk_threads t ON t.room_id = m.room_id AND t.root_seq = m.seq
LEFT JOIN talk_thread_members tm ON tm.room_id = t.room_id AND tm.root_seq = t.root_seq AND tm.user_id = @user_id
WHERE m.room_id = @room_id AND m.seq > @seq AND NOT (m.kind = 1 AND m.ref > 0) ORDER BY m.seq LIMIT @lim;

-- The read point moves forward only and never past the last message; the
-- count of written messages read comes from the message there (one
-- primary key lookup).
-- name: TalkMarkRead :one
WITH t AS (
    SELECT greatest(m.read_seq, least(@seq::bigint, r.last_seq))::bigint AS s
    FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id WHERE m.room_id = @room_id AND m.user_id = @user_id
)
UPDATE talk_members m SET read_seq = t.s,
    read_msgs = greatest(m.read_msgs, coalesce((SELECT x.num FROM talk_messages x WHERE x.room_id = @room_id AND x.seq = t.s), 0))
FROM t WHERE m.room_id = @room_id AND m.user_id = @user_id RETURNING m.read_seq, m.read_msgs;

-- The person's rooms, most recent first, each with its last message (a
-- deleted one left out, so its words do not stay as the room's line), the
-- other person of a direct room and whether the person still lacks its
-- keys: one statement for the whole list.
-- name: TalkRoomList :many
SELECT r.id, r.kind, r.name, r.gen, r.rotate, r.last_seq, r.last_at, r.members, m.read_seq, m.role, r.msgs, m.read_msgs, r.copilot, r.file_id, r.standard,
       r.description, r.open_org, r.open_team, r.link_token, r.picture_at,
       coalesce(lm.seq, 0)::bigint AS last_msg_seq, coalesce(lm.sender_id, 0)::bigint AS last_sender, lm.body AS last_body,
       coalesce(lm.created_at, r.created_at) AS last_msg_at,
       coalesce(p.id, 0)::bigint AS peer_id, coalesce(p.username, '')::text AS peer_username,
       coalesce(p.display_name, '')::text AS peer_display_name, coalesce(p.read_seq, 0)::bigint AS peer_read, m.favourite, m.muted,
       (r.gen > 0 AND NOT EXISTS (SELECT 1 FROM talk_room_keys k WHERE k.room_id = r.id AND k.gen = r.gen AND k.user_id = m.user_id))::boolean AS waiting,
       (SELECT coalesce(sum(t.replies - tw.read_replies), 0) FROM talk_thread_members tw
        JOIN talk_threads t ON t.room_id = tw.room_id AND t.root_seq = tw.root_seq
        WHERE tw.user_id = m.user_id AND tw.room_id = r.id)::bigint AS thread_unread,
       (SELECT count(*) FROM talk_scheduled sc WHERE sc.sender_id = m.user_id AND sc.room_id = r.id)::bigint AS scheduled,
       (SELECT count(*) FROM talk_scheduled sc WHERE sc.sender_id = m.user_id AND sc.room_id = r.id AND sc.stale)::bigint AS scheduled_stale
FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id
LEFT JOIN LATERAL (
    SELECT seq, sender_id, body, created_at FROM talk_messages x
    WHERE x.room_id = r.id AND x.kind = 1 AND x.ref = 0
      AND NOT EXISTS (SELECT 1 FROM talk_messages d WHERE d.room_id = r.id AND d.ref = x.seq AND d.kind = 3)
    ORDER BY x.seq DESC LIMIT 1
) lm ON true
LEFT JOIN LATERAL (
    SELECT u.id, u.username, u.display_name, o.read_seq FROM talk_members o JOIN users u ON u.id = o.user_id
    WHERE r.kind = 'direct' AND o.room_id = r.id AND o.user_id <> m.user_id LIMIT 1
) p ON true
-- A meeting is reached by its link only, never listed (meetings.go).
-- A chat the person hid is left out until a written message came after
-- (rooms.go Hide).
WHERE m.user_id = $1 AND r.kind <> 'meeting' AND (m.hidden_upto IS NULL OR r.msgs > m.hidden_upto)
ORDER BY m.favourite DESC, r.last_at DESC, r.id DESC;

-- Key requests the person can answer: members of rooms the person holds
-- the keys of, who have an identity and lack them.
-- name: TalkOpenRequests :many
SELECT q.room_id, q.user_id, a.pgen, i.public_bundle
FROM talk_members m
JOIN talk_key_requests q ON q.room_id = m.room_id AND q.user_id <> m.user_id
JOIN talk_accounts a ON a.user_id = q.user_id
JOIN talk_identities i ON i.user_id = a.user_id AND i.pgen = a.pgen
WHERE m.user_id = $1 LIMIT 50;

-- A new identity: every room of the person where they lack keys asks for
-- them. Gives the rooms, to tell their members.
-- name: TalkRequestKeys :many
INSERT INTO talk_key_requests (room_id, user_id)
SELECT r.id, $1 FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id
WHERE m.user_id = $1 AND r.gen > 0
  AND NOT EXISTS (SELECT 1 FROM talk_room_keys k WHERE k.room_id = r.id AND k.gen = r.gen AND k.user_id = $1)
ON CONFLICT DO NOTHING
RETURNING room_id;

-- name: TalkRequestKey :exec
INSERT INTO talk_key_requests (room_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: TalkDeleteRequest :exec
DELETE FROM talk_key_requests WHERE room_id = $1 AND user_id = $2;

-- Members of a room to tell, for a key request (bounded: the first online
-- device answers).
-- name: TalkRoomsMembers :many
SELECT DISTINCT user_id FROM talk_members WHERE room_id = ANY(@rooms::bigint[]) AND user_id <> @not_user LIMIT 2000;

-- People who hear someone's presence: those sharing a direct room or a
-- group of at most 50 with them.
-- name: TalkContacts :many
SELECT DISTINCT o.user_id FROM talk_members m
JOIN talk_rooms r ON r.id = m.room_id AND (r.kind = 'direct' OR r.members <= 50)
JOIN talk_members o ON o.room_id = m.room_id AND o.user_id <> m.user_id
WHERE m.user_id = $1;

-- Whether a person's presence may be shown, per person asked about.
-- name: TalkPresenceSwitches :many
SELECT user_id, show_online, show_last_seen, show_typing FROM talk_accounts WHERE user_id = ANY(@ids::bigint[]);

-- People who may be put in a room: existing, not disabled.
-- name: TalkPeople :many
SELECT id, username, display_name, kind FROM users WHERE id = ANY(@ids::bigint[]) AND disabled_at IS NULL;

-- The person's passkeys with their PRF wraps, if any: which wrap a
-- passkey's secret opens, and which passkey a new wrap belongs to.
-- name: TalkPasskeyWraps :many
SELECT p.id, p.credential_id, w.wrap FROM passkeys p
LEFT JOIN talk_unlock_wraps w ON w.passkey_id = p.id
WHERE p.user_id = $1;

-- name: TalkPutUnlockWrap :exec
INSERT INTO talk_unlock_wraps (passkey_id, user_id, wrap) VALUES ($1, $2, $3)
ON CONFLICT (passkey_id) DO UPDATE SET wrap = EXCLUDED.wrap, created_at = now();

-- A file's chat follows the file's access (internal/talk/fileaccess): the
-- rooms to look at after a change that may have taken someone's sight of
-- a file, and their members. These run in a job, never on a request.

-- The file chats of the given people.
-- name: TalkFileRoomsOfUsers :many
SELECT DISTINCT r.id, r.file_id::bigint AS file_id FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id
WHERE m.user_id = ANY(@users::bigint[]) AND r.file_id IS NOT NULL;

-- The file chats of files at or below a place in a storage.
-- name: TalkFileRoomsUnder :many
SELECT r.id, r.file_id::bigint AS file_id FROM fs_entries e JOIN talk_rooms r ON r.file_id = e.id
WHERE e.storage_key = @storage_key AND (e.path = @path::text OR starts_with(e.path, @path::text || '/')) AND r.members > 0;

-- The file chats of every file in a storage.
-- name: TalkFileRoomsInStorage :many
SELECT r.id, r.file_id::bigint AS file_id FROM talk_rooms r JOIN fs_entries e ON e.id = r.file_id
WHERE r.file_id IS NOT NULL AND r.members > 0 AND e.storage_key = $1;

-- File chats with members whose file is gone or in the trash, where
-- nobody can read it: looked at after every delete or move (a move to
-- other storage, or over another file, leaves the old id behind).
-- name: TalkFileRoomsLost :many
SELECT r.id, r.file_id::bigint AS file_id FROM talk_rooms r LEFT JOIN fs_entries e ON e.id = r.file_id
WHERE r.file_id IS NOT NULL AND r.members > 0 AND (e.id IS NULL OR starts_with(e.storage_key, 'trash:'));

-- Every file chat with members (the daily sweep).
-- name: TalkFileRoomsAll :many
SELECT id, file_id::bigint AS file_id FROM talk_rooms WHERE file_id IS NOT NULL AND members > 0;

-- The members of a room as Files needs them to check what they see.
-- name: TalkRoomPeople :many
SELECT m.user_id, u.username, u.kind, (u.disabled_at IS NOT NULL)::boolean AS disabled
FROM talk_members m JOIN users u ON u.id = m.user_id WHERE m.room_id = $1;

-- Whether the person holds the key of a generation.
-- name: TalkHasRoomKey :one
SELECT EXISTS (SELECT 1 FROM talk_room_keys WHERE room_id = $1 AND gen = $2 AND user_id = $3)::boolean;

-- Conversations (docs/plans/talk.md, section 4a): Note to self, open
-- conversations, links, descriptions and pictures, and a joinable room's
-- sealed copy.

-- name: TalkCreateGroup :one
INSERT INTO talk_rooms (kind, name, description, created_by, members, open_org, open_team, standard, rotate)
VALUES ('group', @name, @description, @created_by, @members, @open_org, sqlc.narg(open_team), @standard, NOT @standard::boolean) RETURNING id;

-- The person's Note to self, made once (direct_key 'self:<id>').
-- name: TalkCreateSelf :one
INSERT INTO talk_rooms (kind, direct_key, created_by, members) VALUES ('self', $1, $2, 1)
ON CONFLICT (direct_key) DO NOTHING RETURNING id;

-- name: TalkSetAbout :exec
UPDATE talk_rooms SET name = $2, description = $3 WHERE id = $1;

-- Who can find a group and its link. Not joinable any more: its sealed
-- copies go in the same statement; and so do the guests who came by a
-- link that is no longer the room's.
-- name: TalkSetAccess :exec
WITH r AS (
    UPDATE talk_rooms t SET open_org = @open_org, open_team = sqlc.narg(open_team), link_token = sqlc.narg(link_token)
    WHERE t.id = @id RETURNING t.id, t.link_token, (t.open_org OR t.open_team IS NOT NULL OR t.link_token IS NOT NULL) AS joinable
), c AS (
    DELETE FROM talk_room_copies c USING r WHERE c.room_id = r.id AND NOT r.joinable
)
DELETE FROM talk_guests g USING r WHERE g.room_id = r.id AND g.link IS DISTINCT FROM r.link_token;

-- Whether the person is in a team (an open conversation's team).
-- name: TalkInTeam :one
SELECT EXISTS (SELECT 1 FROM team_members WHERE team_id = $1 AND user_id = $2)::boolean;

-- The person's teams, for choosing whom a conversation is open to.
-- name: TalkMyTeams :many
SELECT t.id, t.name FROM team_members m JOIN teams t ON t.id = m.team_id WHERE m.user_id = $1 ORDER BY lower(t.name) LIMIT 200;

-- Open conversations the person may join and is not in: those open to
-- everyone (for an account of kind user) and those of the person's teams,
-- most recently active first. Two index scans in a UNION, then the
-- person's own memberships taken out by primary key.
-- name: TalkOpenRooms :many
SELECT r.id, r.name, r.description, r.members, r.picture_at, r.open_team, coalesce(t.name, '')::text AS team_name, r.last_at
FROM (
    SELECT x.id FROM talk_rooms x WHERE x.open_org AND @org::boolean
    UNION
    SELECT x.id FROM team_members tm JOIN talk_rooms x ON x.open_team = tm.team_id WHERE tm.user_id = @user_id
) o
JOIN talk_rooms r ON r.id = o.id
LEFT JOIN teams t ON t.id = r.open_team
WHERE NOT EXISTS (SELECT 1 FROM talk_members m WHERE m.room_id = r.id AND m.user_id = @user_id)
  AND (@q::text = '' OR strpos(lower(r.name), lower(@q::text)) > 0)
ORDER BY r.last_at DESC, r.id DESC
LIMIT @lim;

-- What a joiner may see of a room before joining, and whether they may.
-- name: TalkJoinable :one
SELECT r.id, r.kind, r.name, r.description, r.members, r.picture_at, r.gen, r.open_org, r.open_team, r.link_token, r.standard,
       (r.open_team IS NOT NULL AND EXISTS (SELECT 1 FROM team_members tm WHERE tm.team_id = r.open_team AND tm.user_id = @user_id))::boolean AS in_team,
       EXISTS (SELECT 1 FROM talk_members m WHERE m.room_id = r.id AND m.user_id = @user_id)::boolean AS member
FROM talk_rooms r WHERE r.id = @id;

-- name: TalkRoomByLink :one
SELECT id FROM talk_rooms WHERE link_token = $1;

-- name: TalkPutCopy :exec
INSERT INTO talk_room_copies (room_id, gen, sealed, created_by) VALUES ($1, $2, $3, $4) ON CONFLICT (room_id, gen) DO NOTHING;

-- A joinable room's copies with their generations' records, for a joiner.
-- name: TalkCopies :many
SELECT c.gen, c.sealed, g.creator_id, g.creator_pgen, g.commitment, g.signature
FROM talk_room_copies c JOIN talk_generations g ON g.room_id = c.room_id AND g.gen = c.gen
WHERE c.room_id = $1 ORDER BY c.gen;

-- The commitments of a room's generations, to check copies against.
-- name: TalkCommitments :many
SELECT gen, commitment FROM talk_generations WHERE room_id = $1 ORDER BY gen;

-- Whether a person keeps their own sealed copy (only then may their
-- device make a room's).
-- name: TalkKeepsSealedCopy :one
SELECT (unlock_sealed IS NOT NULL AND length(unlock_sealed) > 0)::boolean FROM talk_accounts WHERE user_id = $1;

-- name: TalkPutPicture :exec
WITH p AS (
    INSERT INTO talk_room_pictures (room_id, mime, data) VALUES ($1, $2, $3)
    ON CONFLICT (room_id) DO UPDATE SET mime = EXCLUDED.mime, data = EXCLUDED.data
)
UPDATE talk_rooms SET picture_at = now() WHERE id = $1;

-- name: TalkDeletePicture :exec
WITH p AS (DELETE FROM talk_room_pictures WHERE room_id = $1)
UPDATE talk_rooms SET picture_at = NULL WHERE id = $1;

-- name: TalkPicture :one
SELECT mime, data FROM talk_room_pictures WHERE room_id = $1;

-- A direct chat or Note to self out of the person's list until its next
-- written message (rooms.go Hide): the count of written messages now.
-- name: TalkHide :execrows
UPDATE talk_members m SET hidden_upto = r.msgs FROM talk_rooms r
WHERE m.room_id = @room_id AND m.user_id = @user_id AND r.id = m.room_id AND r.kind IN ('direct', 'self');

-- The person's hidden chat back in their list (they started it again).
-- name: TalkUnhide :exec
UPDATE talk_members SET hidden_upto = NULL WHERE room_id = @room_id AND user_id = @user_id AND hidden_upto IS NOT NULL;

-- The room back in every member's list (a call started in it).
-- name: TalkUnhideAll :exec
UPDATE talk_members SET hidden_upto = NULL WHERE room_id = $1 AND hidden_upto IS NOT NULL;

-- A room muted by the person (on all their devices), or not.
-- name: TalkSetMuted :execrows
UPDATE talk_members SET muted = $3 WHERE room_id = $1 AND user_id = $2;

-- A room among the person's favourites (listed first), or not.
-- name: TalkSetFavourite :execrows
UPDATE talk_members SET favourite = $3 WHERE room_id = $1 AND user_id = $2;

-- The person's chats with unread messages (written ones, and replies in
-- threads they are in), the latest first: Talk's list's counts
-- (TalkRoomList), for the Copilot's my_day (internal/copilot day.go). Muted chats, meetings, Note to
-- self and chats they hid are left out.
-- name: TalkUnreadChats :many
SELECT r.id, r.kind, r.name, r.last_at,
       coalesce(p.display_name, '')::text AS peer_display_name, coalesce(p.username, '')::text AS peer_username,
       (greatest(r.msgs - m.read_msgs, 0) + (SELECT coalesce(sum(greatest(t.replies - tw.read_replies, 0)), 0) FROM talk_thread_members tw
        JOIN talk_threads t ON t.room_id = tw.room_id AND t.root_seq = tw.root_seq
        WHERE tw.user_id = m.user_id AND tw.room_id = r.id))::bigint AS unread
FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id
LEFT JOIN LATERAL (
    SELECT u.username, u.display_name FROM talk_members o JOIN users u ON u.id = o.user_id
    WHERE r.kind = 'direct' AND o.room_id = r.id AND o.user_id <> m.user_id LIMIT 1
) p ON true
WHERE m.user_id = $1 AND r.kind NOT IN ('meeting', 'self') AND NOT m.muted AND (m.hidden_upto IS NULL OR r.msgs > m.hidden_upto)
  AND (r.msgs > m.read_msgs OR EXISTS (SELECT 1 FROM talk_thread_members tw JOIN talk_threads t ON t.room_id = tw.room_id AND t.root_seq = tw.root_seq
        WHERE tw.user_id = m.user_id AND tw.room_id = r.id AND t.replies > tw.read_replies))
ORDER BY r.last_at DESC, r.id DESC
LIMIT $2;
