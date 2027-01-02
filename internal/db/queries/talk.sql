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

-- name: TalkMemberAccess :one
SELECT m.role, r.far, (r.host <> '')::boolean AS elsewhere FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id WHERE m.room_id = $1 AND m.user_id = $2;

-- name: TalkMemberRole :one
SELECT role FROM talk_members WHERE room_id = $1 AND user_id = $2;

-- A Standard room is made with nothing to rotate: it has no keys.
-- name: TalkCreateRoom :one
INSERT INTO talk_rooms (kind, name, direct_key, created_by, members, standard, rotate) VALUES ($1, $2, $3, $4, $5, @standard, NOT @standard::boolean) RETURNING *;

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

-- After every change of who is in it (rev: servers.go).
-- name: TalkCountMembers :exec
UPDATE talk_rooms SET members = (SELECT count(*) FROM talk_members WHERE room_id = $1), rev = rev + (host = '')::int WHERE id = $1;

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

-- Everyone in the room: a new key is made from this list, by the web and
-- the phones' apps, and one without the last of them is refused.
-- name: TalkMembers :many
SELECT m.user_id, m.role, m.read_seq, u.username, u.display_name, u.kind,
       (a.user_id IS NOT NULL)::boolean AS has_keys, r.standard
FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id JOIN users u ON u.id = m.user_id
LEFT JOIN talk_accounts a ON a.user_id = m.user_id
WHERE m.room_id = $1 ORDER BY lower(coalesce(nullif(u.display_name, ''), u.username));

-- Everyone else who wrote in the room: those who left or were taken out,
-- and accounts since deleted (found false).
-- One step in the index per writer, however many messages there are.
-- name: TalkOtherWriters :many
WITH RECURSIVE w AS (
    (SELECT m.sender_id FROM talk_messages m WHERE m.room_id = @room_id AND m.sender_id > 0 ORDER BY m.sender_id LIMIT 1)
    UNION ALL
    SELECT n.sender_id FROM w CROSS JOIN LATERAL (
        SELECT m.sender_id FROM talk_messages m WHERE m.room_id = @room_id AND m.sender_id > w.sender_id ORDER BY m.sender_id LIMIT 1) n
)
SELECT w.sender_id, coalesce(u.username, '')::text AS username, coalesce(u.display_name, '')::text AS display_name, (u.id IS NOT NULL)::boolean AS found
FROM w LEFT JOIN users u ON u.id = w.sender_id WHERE w.sender_id <> ALL(@members::bigint[]);

-- name: TalkInsertGeneration :exec
INSERT INTO talk_generations (room_id, gen, creator_id, creator_pgen, commitment, signature) VALUES ($1, $2, $3, $4, $5, $6);

-- name: TalkSetGeneration :exec
UPDATE talk_rooms SET gen = $2, rotate = false WHERE id = $1;

-- The host of a chat of two was put back from a backup, and the other server
-- has later keys: the next key follows theirs.
-- name: TalkKeysMovedOn :execrows
UPDATE talk_rooms SET gen = sqlc.arg(theirs), rotate = true
WHERE id = sqlc.arg(id) AND host = '' AND far AND NOT standard AND kind = 'direct'
  AND gen < sqlc.arg(theirs) AND gen + sqlc.arg(most)::integer >= sqlc.arg(theirs);

-- A wrap once given is never replaced (another member cannot spoil it).
-- name: TalkInsertRoomKey :exec
INSERT INTO talk_room_keys (room_id, gen, user_id, wrap) VALUES ($1, $2, $3, $4)
ON CONFLICT (room_id, gen, user_id) DO NOTHING;

-- name: TalkGenerations :many
SELECT gen, creator_id, creator_pgen, commitment, signature FROM talk_generations WHERE room_id = $1 ORDER BY gen;

-- The person's wraps added after n, with their generations: what a device
-- lacks, in one statement whatever the number of rooms.
-- name: TalkRoomKeysAfter :many
SELECT k.room_id, k.gen, k.wrap, k.n, g.creator_id, g.creator_pgen, g.commitment, g.signature, r.far
FROM talk_room_keys k JOIN talk_generations g ON g.room_id = k.room_id AND g.gen = k.gen JOIN talk_rooms r ON r.id = k.room_id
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
-- Gives the members to deliver to (not one who deleted the chat with the
-- message this one refers to) and, for a reply, the thread's replies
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
-- Gives too what a written message's notification needs (messages.go,
-- tellMessage), so the send stays one statement: who is told (the members
-- but the sender and those who muted the chat), the room's kind and name,
-- and for a written message in the chat itself the sender's name (their
-- display name, else their user name; empty for a bot or a guest).
--
-- at_seq: a message of a chat another server numbers (servers.go), with
-- the number, count and time it has there; 0 for all others, which only
-- a chat numbered here takes. The sender was checked there; it may be of
-- an earlier generation than the last one. Its count never goes back: the
-- other server's does when it is restored from a backup, and what came then
-- would not be unread here.
--
-- A written message of a chat whose messages expire gets its time here
-- (expiry.go), and a reply goes no later than its thread's first message.
-- Nothing is said about a message that has expired (kind 0).
-- name: TalkSend :one
WITH r AS (
    UPDATE talk_rooms tr SET last_seq = CASE WHEN @at_seq::bigint > 0 THEN @at_seq::bigint ELSE tr.last_seq + 1 END,
        msgs = CASE WHEN @at_seq::bigint > 0 THEN greatest(@at_num::bigint, tr.msgs + (@kind::smallint = 1 AND @ref::bigint = 0)::int) ELSE tr.msgs + (@kind::smallint = 1 AND @ref::bigint = 0)::int END,
        last_at = CASE WHEN @kind::smallint = 1 AND @ref::bigint = 0 THEN coalesce(sqlc.narg(at)::timestamptz, now()) ELSE tr.last_at END
    WHERE tr.id = @room_id AND tr.standard = @standard::boolean
      AND CASE WHEN @at_seq::bigint > 0 THEN tr.gen >= @gen ELSE tr.gen = @gen AND NOT tr.rotate END
      AND CASE WHEN @at_seq::bigint > 0 THEN tr.host <> '' AND @at_seq::bigint > tr.last_seq ELSE tr.host = '' END
      AND (@system::boolean OR EXISTS (SELECT 1 FROM talk_members em WHERE em.room_id = @room_id AND em.user_id = @sender_id))
      AND (@kind::smallint <> 1 OR @ref::bigint = 0 OR EXISTS (
          SELECT 1 FROM talk_messages rt WHERE rt.room_id = @room_id AND rt.seq = @ref::bigint AND rt.kind = 1 AND rt.ref = 0))
      AND (@kind::smallint NOT IN (2, 3) OR EXISTS (
          SELECT 1 FROM talk_messages own WHERE own.room_id = @room_id AND own.seq = @ref::bigint AND own.sender_id = @sender_id))
      AND (@ref::bigint = 0 OR NOT EXISTS (
          SELECT 1 FROM talk_messages ex WHERE ex.room_id = @room_id AND ex.seq = @ref::bigint AND ex.kind = 0))
    RETURNING tr.last_seq, tr.msgs, tr.kind, tr.name, tr.far, tr.expire_secs,
        -- In a chat with another server a message sent later is still kept
        -- as such while it goes (scheduled.go, Release).
        (@later::boolean OR (tr.far AND EXISTS (SELECT 1 FROM talk_scheduled sl
            WHERE sl.room_id = tr.id AND sl.sender_id = @sender_id AND sl.client_id = @client_id AND NOT sl.stale))) AS later
), ins AS (
    INSERT INTO talk_messages (room_id, seq, sender_id, client_id, kind, ref, gen, body, num, words, created_at, expires_at)
    SELECT @room_id, r.last_seq, @sender_id, @client_id, @kind::smallint, @ref::bigint, @gen, @body, r.msgs, sqlc.narg(words)::text, coalesce(sqlc.narg(at)::timestamptz, now()),
           CASE WHEN @kind::smallint = 1 THEN least(
               -- In a copy of another server's chat, when its host says.
               CASE WHEN @at_seq::bigint > 0 THEN sqlc.narg(expires)::timestamptz WHEN r.expire_secs > 0 THEN now() + make_interval(secs => r.expire_secs) END,
               (SELECT rt.expires_at FROM talk_messages rt WHERE rt.room_id = @room_id AND rt.seq = @ref::bigint AND @ref::bigint > 0)) END
    FROM r
    RETURNING talk_messages.seq, talk_messages.created_at, talk_messages.num
), rd AS (
    -- Who sends has read what is there; one sent later goes while its
    -- sender is away, so it counts as read and what came before does not.
    UPDATE talk_members rm SET unread_mark = rm.unread_mark AND r.later,
        read_seq = CASE WHEN r.later AND rm.read_msgs + (@ref::bigint = 0)::int < ins.num THEN rm.read_seq ELSE ins.seq END,
        read_msgs = CASE WHEN r.later THEN rm.read_msgs + (@ref::bigint = 0)::int ELSE ins.num END
    FROM ins, r WHERE rm.room_id = @room_id AND rm.user_id = @sender_id
), th AS (
    INSERT INTO talk_threads AS t (room_id, root_seq, replies, last_seq, last_at)
    SELECT @room_id, @ref::bigint, 1, ins.seq, ins.created_at FROM ins WHERE @kind::smallint = 1 AND @ref::bigint > 0
    ON CONFLICT (room_id, root_seq) DO UPDATE SET replies = t.replies + 1, last_seq = EXCLUDED.last_seq, last_at = EXCLUDED.last_at
    RETURNING t.replies
), tw AS (
    INSERT INTO talk_thread_members AS w (room_id, root_seq, user_id, read_replies, notified_replies)
    SELECT @room_id, @ref::bigint, @sender_id, th.replies, th.replies FROM th
    -- Somebody without an account here (0) follows no thread.
    WHERE @sender_id::bigint > 0 AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @sender_id AND g.room_id = @room_id AND g.seq = @ref::bigint)
    ON CONFLICT (room_id, root_seq, user_id) DO UPDATE SET read_replies = EXCLUDED.read_replies, notified_replies = EXCLUDED.notified_replies
), ta AS (
    INSERT INTO talk_thread_members (room_id, root_seq, user_id)
    SELECT @room_id, @ref::bigint, rt.sender_id FROM th, talk_messages rt
    WHERE rt.room_id = @room_id AND rt.seq = @ref::bigint AND rt.sender_id <> @sender_id
      AND EXISTS (SELECT 1 FROM users u WHERE u.id = rt.sender_id)
      -- Not into a thread of a chat they deleted since (cleared_seq).
      AND NOT EXISTS (SELECT 1 FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = rt.sender_id AND cm.cleared_seq >= rt.seq)
      -- Nor into one whose first message they removed.
      AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = rt.sender_id AND g.room_id = @room_id AND g.seq = rt.seq)
    ON CONFLICT DO NOTHING
)
SELECT ins.seq, ins.created_at, ins.num, r.later::boolean AS later, m.members, m.notified, r.kind AS room_kind, r.name AS room_name, r.far, (r.far AND NOT @standard::boolean)::boolean AS between,
       (CASE WHEN @kind::smallint = 1 AND @ref::bigint = 0 THEN coalesce((
           SELECT coalesce(nullif(u.display_name, ''), u.username) FROM users u WHERE u.id = @sender_id AND (u.disabled_at IS NULL OR u.kind = 'remote')), '')
        ELSE '' END)::text AS sender_name,
       coalesce((SELECT th.replies FROM th), 0)::bigint AS replies,
       (SELECT array_agg(f.u)::bigint[] FROM (
           SELECT x.user_id AS u FROM talk_thread_members x WHERE x.room_id = @room_id AND x.root_seq = @ref::bigint AND EXISTS (SELECT 1 FROM th)
           UNION SELECT @sender_id::bigint WHERE EXISTS (SELECT 1 FROM th)
           UNION SELECT rt.sender_id FROM talk_messages rt WHERE rt.room_id = @room_id AND rt.seq = @ref::bigint AND EXISTS (SELECT 1 FROM th)
       ) f) AS following
FROM ins, r, LATERAL (
    SELECT array_agg(tm.user_id) FILTER (WHERE @ref::bigint = 0 OR (tm.cleared_seq < @ref::bigint
               -- Who removed the message it is about hears nothing of it.
               AND NOT tm.user_id = ANY(ARRAY(SELECT g.user_id FROM talk_removed g WHERE g.room_id = @room_id AND g.seq = @ref::bigint))))::bigint[] AS members,
           array_agg(tm.user_id) FILTER (WHERE tm.user_id <> @sender_id AND NOT tm.muted)::bigint[] AS notified
    FROM talk_members tm WHERE tm.room_id = @room_id) m;

-- A page of the chat's messages before a sequence number, newest first
-- (scrolling back): one index range on the primary key. Replies in
-- threads are left out (the thread lists them); a thread's root comes
-- with its replies, last reply and the person's unread in it. The
-- replies shown are those not deleted (a deletion is a kind-3 message of
-- the reply's sender naming it; talk_threads.replies counts every reply
-- ever written, which the unread counts are kept against), counted from
-- talk_messages_ref only for a root that has a thread. What the person
-- deleted with the chat (cleared_seq) is not theirs any more, and nor is
-- what refers to it since: an edit carries the message's words again.
-- The same goes for messages they removed one by one (talk_removed).
-- name: TalkMessagesBefore :many
SELECT m.seq, m.sender_id, m.kind, m.ref, m.gen, m.body, m.created_at,
       (CASE WHEN t.root_seq IS NULL THEN 0 ELSE (
           SELECT count(*) FROM talk_messages y WHERE y.room_id = m.room_id AND y.ref = m.seq AND y.ref > 0 AND y.kind = 1
             AND NOT EXISTS (SELECT 1 FROM talk_messages d
                             WHERE d.room_id = y.room_id AND d.ref = y.seq AND d.ref > 0 AND d.kind = 3 AND d.sender_id = y.sender_id)
             AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = y.room_id AND g.seq = y.seq)
       ) END)::bigint AS replies, t.last_at AS thread_at,
       coalesce(t.replies - tm.read_replies, 0)::bigint AS thread_unread
FROM talk_messages m
LEFT JOIN talk_threads t ON t.room_id = m.room_id AND t.root_seq = m.seq
LEFT JOIN talk_thread_members tm ON tm.room_id = t.room_id AND tm.root_seq = t.root_seq AND tm.user_id = @user_id
WHERE m.room_id = @room_id AND m.seq < @seq
  AND m.seq > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0)
  AND (m.ref = 0 OR m.ref > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0))
  AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = @room_id AND g.seq IN (m.seq, m.ref))
  AND m.kind <> 0 AND NOT (m.kind = 1 AND m.ref > 0) ORDER BY m.seq DESC LIMIT @lim;

-- The chat's messages after a sequence number, oldest first (catching
-- up), as TalkMessagesBefore.
-- name: TalkMessagesAfter :many
SELECT m.seq, m.sender_id, m.kind, m.ref, m.gen, m.body, m.created_at,
       (CASE WHEN t.root_seq IS NULL THEN 0 ELSE (
           SELECT count(*) FROM talk_messages y WHERE y.room_id = m.room_id AND y.ref = m.seq AND y.ref > 0 AND y.kind = 1
             AND NOT EXISTS (SELECT 1 FROM talk_messages d
                             WHERE d.room_id = y.room_id AND d.ref = y.seq AND d.ref > 0 AND d.kind = 3 AND d.sender_id = y.sender_id)
             AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = y.room_id AND g.seq = y.seq)
       ) END)::bigint AS replies, t.last_at AS thread_at,
       coalesce(t.replies - tm.read_replies, 0)::bigint AS thread_unread
FROM talk_messages m
LEFT JOIN talk_threads t ON t.room_id = m.room_id AND t.root_seq = m.seq
LEFT JOIN talk_thread_members tm ON tm.room_id = t.room_id AND tm.root_seq = t.root_seq AND tm.user_id = @user_id
WHERE m.room_id = @room_id AND m.seq > @seq
  AND m.seq > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0)
  AND (m.ref = 0 OR m.ref > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0))
  AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = @room_id AND g.seq IN (m.seq, m.ref))
  AND m.kind <> 0 AND NOT (m.kind = 1 AND m.ref > 0) ORDER BY m.seq LIMIT @lim;

-- Clamp the device's request to the visible end of the room. A writer
-- may wait for a newer receipt, so take both maxima on the member being
-- updated. The last message up to the resulting point carries the written
-- count (what hung on an expired message leaves no row).
-- name: TalkMarkRead :one
WITH target AS (
    SELECT least(@seq::bigint, r.last_seq) AS seq, r.far FROM talk_rooms r WHERE r.id = @room_id
)
UPDATE talk_members m SET unread_mark = false, read_seq = greatest(m.read_seq, target.seq),
    read_msgs = greatest(m.read_msgs, coalesce((SELECT x.num FROM talk_messages x
        WHERE x.room_id = m.room_id AND x.seq <= greatest(m.read_seq, target.seq) ORDER BY x.seq DESC LIMIT 1), 0))
FROM target WHERE m.room_id = @room_id AND m.user_id = @user_id RETURNING m.read_seq, m.read_msgs, target.far;

-- The person's rooms, most recent first, each with its last message (a
-- deleted one left out, so its words do not stay as the room's line), the
-- other person of a direct room and whether the person still lacks its
-- keys: one statement for the whole list.
-- name: TalkRoomList :many
SELECT r.id, r.kind, r.name, r.gen, r.rotate, r.last_seq, r.last_at, r.members, m.read_seq, m.role, r.msgs, m.read_msgs, r.copilot, r.standard,
       r.description, r.open_org, r.open_team, r.link_token, r.picture_at,
       coalesce(lm.seq, 0)::bigint AS last_msg_seq, coalesce(lm.sender_id, 0)::bigint AS last_sender, lm.body AS last_body,
       coalesce(lm.created_at, r.created_at) AS last_msg_at,
       coalesce(p.id, 0)::bigint AS peer_id, coalesce(p.username, '')::text AS peer_username,
       r.far, (r.host <> '')::boolean AS elsewhere, (CASE WHEN r.direct_key LIKE 'gone:%' THEN 'refused' ELSE coalesce(fc.state, '') END)::text AS far_state, r.host, r.host_room, r.calls_url,
       (CASE WHEN r.host = '' THEN m.user_id ELSE coalesce((SELECT nr.number FROM talk_numbers nr WHERE nr.room_id = r.id AND nr.user_id = m.user_id), 0) END)::bigint AS number,
       coalesce(p.display_name, '')::text AS peer_display_name, coalesce(p.read_seq, 0)::bigint AS peer_read, m.favourite, m.muted, m.cleared_seq, m.unread_mark,
       (r.gen > 0 AND NOT EXISTS (SELECT 1 FROM talk_room_keys k WHERE k.room_id = r.id AND k.gen = r.gen AND k.user_id = m.user_id))::boolean AS waiting,
       (SELECT coalesce(sum(t.replies - tw.read_replies), 0) FROM talk_thread_members tw
        JOIN talk_threads t ON t.room_id = tw.room_id AND t.root_seq = tw.root_seq
        WHERE tw.user_id = m.user_id AND tw.room_id = r.id)::bigint AS thread_unread,
       (SELECT count(*) FROM talk_scheduled sc WHERE sc.sender_id = m.user_id AND sc.room_id = r.id)::bigint AS scheduled,
       (SELECT count(*) FROM talk_scheduled sc WHERE sc.sender_id = m.user_id AND sc.room_id = r.id AND sc.stale)::bigint AS scheduled_stale,
       EXISTS (SELECT 1 FROM talk_pins tp WHERE tp.room_id = r.id AND tp.seq > m.cleared_seq
           AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = m.user_id AND g.room_id = r.id AND g.seq = tp.seq))::boolean AS pinned,
       r.expire_secs,
       -- Those they removed, and those that expired for everyone.
       (r.expired + (SELECT count(*) FROM talk_removed g WHERE g.user_id = m.user_id AND g.room_id = r.id))::bigint AS removed,
       ((SELECT count(*) FROM talk_removed g JOIN talk_messages x ON x.room_id = g.room_id AND x.seq = g.seq
        WHERE g.user_id = m.user_id AND g.room_id = r.id AND g.seq > m.read_seq AND x.kind = 1 AND x.ref = 0 AND x.num > m.read_msgs)
        + (SELECT count(*) FROM talk_messages x WHERE x.room_id = r.id AND x.kind = 0 AND x.ref = 0 AND x.seq > m.read_seq AND x.num > m.read_msgs))::bigint AS removed_unread
FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id
LEFT JOIN LATERAL (
    SELECT seq, sender_id, body, created_at FROM talk_messages x
    WHERE x.room_id = r.id AND x.kind = 1 AND x.ref = 0 AND x.seq > m.cleared_seq
      AND NOT EXISTS (SELECT 1 FROM talk_messages d WHERE d.room_id = r.id AND d.ref = x.seq AND d.kind = 3)
      AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = m.user_id AND g.room_id = r.id AND g.seq = x.seq)
    ORDER BY x.seq DESC LIMIT 1
) lm ON true
LEFT JOIN LATERAL (
    SELECT u.id, u.username, u.display_name, o.read_seq FROM talk_members o JOIN users u ON u.id = o.user_id
    WHERE r.kind = 'direct' AND o.room_id = r.id AND o.user_id <> m.user_id LIMIT 1
) p ON true
LEFT JOIN talk_contacts fc ON r.far AND fc.user_id = m.user_id AND fc.far_id = p.id
-- A meeting is reached by its link only, never listed (meetings.go).
-- A chat the person hid is left out until a written message came after
-- (rooms.go Hide).
WHERE m.user_id = $1 AND r.kind <> 'meeting' AND (m.hidden_upto IS NULL OR r.msgs > m.hidden_upto)
ORDER BY m.favourite DESC, r.last_at DESC, r.id DESC;

-- The person's unread messages in the chats they list and have not muted:
-- the number on Hearth Talk's icon, which the app itself counts the same
-- way from the list (its unread, summed). between: with the Encrypted chats
-- between servers, which an app may not be able to read.
-- name: TalkUnreadTotal :one
SELECT coalesce(sum(greatest(r.msgs - m.read_msgs
    - (SELECT count(*) FROM talk_removed g JOIN talk_messages x ON x.room_id = g.room_id AND x.seq = g.seq
       WHERE g.user_id = m.user_id AND g.room_id = r.id AND g.seq > m.read_seq AND x.kind = 1 AND x.ref = 0 AND x.num > m.read_msgs)
    - (SELECT count(*) FROM talk_messages x WHERE x.room_id = r.id AND x.kind = 0 AND x.ref = 0 AND x.seq > m.read_seq AND x.num > m.read_msgs),
    m.unread_mark::int, 0)), 0)::bigint
FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id
WHERE m.user_id = @user_id AND NOT m.muted AND r.kind <> 'meeting' AND (m.hidden_upto IS NULL OR r.msgs > m.hidden_upto)
  AND (@between::boolean OR NOT r.far OR r.standard);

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
UPDATE talk_rooms SET name = $2, description = $3, rev = rev + (host = '')::int WHERE id = $1;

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
  AND NOT EXISTS (SELECT 1 FROM talk_bans b WHERE b.room_id = r.id AND b.user_id = @user_id)
  AND (@q::text = '' OR strpos(lower(r.name), lower(@q::text)) > 0)
ORDER BY r.last_at DESC, r.id DESC
LIMIT @lim;

-- What a joiner may see of a room before joining, and whether they may.
-- name: TalkJoinable :one
SELECT r.id, r.kind, r.name, r.description, r.members, r.picture_at, r.gen, r.open_org, r.open_team, r.link_token, r.standard,
       (r.open_team IS NOT NULL AND EXISTS (SELECT 1 FROM team_members tm WHERE tm.team_id = r.open_team AND tm.user_id = @user_id))::boolean AS in_team,
       EXISTS (SELECT 1 FROM talk_members m WHERE m.room_id = r.id AND m.user_id = @user_id)::boolean AS member,
       EXISTS (SELECT 1 FROM talk_bans b WHERE b.room_id = r.id AND b.user_id = @user_id)::boolean AS banned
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
UPDATE talk_rooms SET picture_at = now(), rev = rev + (host = '')::int WHERE id = $1;

-- name: TalkDeletePicture :exec
WITH p AS (DELETE FROM talk_room_pictures WHERE room_id = $1)
UPDATE talk_rooms SET picture_at = NULL, rev = rev + (host = '')::int WHERE id = $1;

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

-- Marked unread by the person, to come back to.
-- name: TalkMarkUnread :execrows
UPDATE talk_members SET unread_mark = true WHERE room_id = $1 AND user_id = $2;

-- The chat deleted for one person (deletechat.go): what it held is not
-- given to them again, it leaves their list until its next written
-- message, with nothing unread and out of the favourites. Muted stays.
-- read_seq stays too: the other person of a direct chat must not see it
-- as read.
-- name: TalkClear :execrows
UPDATE talk_members m SET cleared_seq = r.last_seq, hidden_upto = r.msgs, read_msgs = r.msgs, unread_mark = false, favourite = false
FROM talk_rooms r WHERE m.room_id = @room_id AND m.user_id = @user_id AND r.id = m.room_id;

-- Their place in the chat's threads, and their messages to send later in
-- it, go with it.
-- name: TalkClearThreads :exec
DELETE FROM talk_thread_members WHERE room_id = $1 AND user_id = $2;

-- name: TalkClearScheduled :exec
DELETE FROM talk_scheduled WHERE room_id = $1 AND sender_id = $2;

-- Whether nobody can read anything a direct chat or Note to self still
-- holds: every member deleted all that was written. By what each can
-- read, not by the room's last number: a reaction to, or an edit of, a
-- message already deleted by one of them moves that number and gives them
-- nothing (TalkMessagesBefore).
-- name: TalkAllCleared :one
SELECT (r.kind IN ('direct', 'self') AND NOT EXISTS (
    SELECT 1 FROM talk_members m JOIN users u ON u.id = m.user_id JOIN talk_messages x ON x.room_id = m.room_id AND x.seq > m.cleared_seq AND x.kind <> 0
    WHERE m.room_id = r.id AND u.kind <> 'remote' AND (x.ref = 0 OR x.ref > m.cleared_seq))
    -- Somebody of another server reads their own server's copy, once it has all.
    AND (NOT r.far OR r.host <> '' OR EXISTS (SELECT 1 FROM talk_followers f WHERE f.room_id = r.id AND f.sent_seq >= r.last_seq)))::boolean
FROM talk_rooms r WHERE r.id = $1;

-- Whether anyone who is or was in the chat is under a legal hold.
-- name: TalkRoomHeld :one
SELECT EXISTS (SELECT 1 FROM legal_holds h WHERE EXISTS (SELECT 1 FROM talk_members m WHERE m.room_id = @room_id AND m.user_id = h.user_id)
    OR EXISTS (SELECT 1 FROM talk_messages x WHERE x.room_id = @room_id AND x.sender_id = h.user_id))::boolean;

-- What a chat holds, when nobody can read it any more: the messages and
-- what hangs on them. The room, its keys and its count stay, so it goes
-- on where it was; none that expired is left to tell of.
-- name: TalkEmptyMessages :exec
WITH r AS (UPDATE talk_rooms SET expired = 0 WHERE id = $1)
DELETE FROM talk_messages WHERE room_id = $1;

-- name: TalkEmptyAttachments :exec
DELETE FROM talk_attachments WHERE room_id = $1;

-- name: TalkEmptyThreads :exec
DELETE FROM talk_threads WHERE room_id = $1;

-- name: TalkEmptyPins :exec
DELETE FROM talk_pins WHERE room_id = $1;

-- name: TalkEmptyMedia :exec
DELETE FROM talk_media WHERE room_id = $1;

-- A group deleted for everyone: all that names it goes with it (every
-- foreign key to it cascades).
-- name: TalkDeleteRoom :execrows
DELETE FROM talk_rooms WHERE id = $1 AND kind = 'group';

-- A room muted by the person (on all their devices), or not.
-- name: TalkSetMuted :execrows
UPDATE talk_members SET muted = $3 WHERE room_id = $1 AND user_id = $2;

-- A room among the person's favourites (listed first), or not.
-- name: TalkSetFavourite :execrows
UPDATE talk_members SET favourite = $3 WHERE room_id = $1 AND user_id = $2;
