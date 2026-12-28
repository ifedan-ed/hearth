-- Messages that expire (internal/talk expiry.go; migration 00307).

-- name: TalkSetExpiry :exec
UPDATE talk_rooms SET expire_secs = $2 WHERE id = $1;

-- Whether a chat's messages expire or did: people of a server that would
-- keep what goes here are not added to it.
-- name: TalkExpires :one
SELECT (r.expire_secs > 0 OR r.expired > 0 OR EXISTS (
    SELECT 1 FROM talk_messages m WHERE m.room_id = r.id AND m.expires_at IS NOT NULL))::boolean
FROM talk_rooms r WHERE r.id = $1;

-- Files named with a message just sent go when it does (none: they stay).
-- Only the sender's own, in their own message.
-- name: TalkFilesWith :exec
UPDATE talk_attachments a SET expires_at = m.expires_at FROM talk_messages m
WHERE m.room_id = @room_id AND m.seq = @seq AND m.sender_id = @sender_id::bigint AND m.kind = 1
  AND a.room_id = m.room_id AND a.host_id = 0 AND a.uploader_id = @sender_id::bigint AND a.id = ANY(@files::bigint[]);

-- The chats with messages whose time has come. What somebody under a legal
-- hold wrote stays until they are released.
-- name: TalkRoomsExpiring :many
SELECT DISTINCT m.room_id FROM talk_messages m
WHERE m.expires_at IS NOT NULL AND m.expires_at <= now()
  AND NOT EXISTS (SELECT 1 FROM legal_holds h WHERE h.user_id = m.sender_id)
LIMIT 1000;

-- Empties a chat's messages whose time has come, at most lim at once,
-- under the room's lock. Their places stay (kind 0): the numbers go on, a
-- resend finds its message, and unread counts hold.
-- name: TalkExpire :many
UPDATE talk_messages m SET kind = 0, body = ''::bytea, words = NULL, expires_at = NULL
WHERE m.room_id = @room_id AND m.seq IN (
    SELECT x.seq FROM talk_messages x
    WHERE x.room_id = @room_id AND x.expires_at IS NOT NULL AND x.expires_at <= now()
      AND NOT EXISTS (SELECT 1 FROM legal_holds h WHERE h.user_id = x.sender_id)
    ORDER BY x.seq LIMIT @lim)
RETURNING m.seq, m.ref;

-- What hangs on messages just emptied: their edits, reactions and
-- deletions, their places in the details' sections, and who had removed
-- them for themselves (they count for everybody now).
-- name: TalkExpireRest :exec
WITH refs AS (
    DELETE FROM talk_messages m WHERE m.room_id = @room_id AND m.ref > 0 AND m.ref = ANY(@seqs::bigint[]) AND m.kind IN (2, 3, 4)
), media AS (
    DELETE FROM talk_media d WHERE d.room_id = @room_id AND d.seq = ANY(@seqs::bigint[])
), removed AS (
    DELETE FROM talk_removed g WHERE g.room_id = @room_id AND g.seq = ANY(@seqs::bigint[])
)
UPDATE talk_rooms SET expired = expired + cardinality(@seqs::bigint[]) WHERE id = @room_id;

-- name: TalkExpirePins :execrows
DELETE FROM talk_pins WHERE room_id = @room_id AND seq = ANY(@seqs::bigint[]);

-- Threads go with their first message. Gives who was in them.
-- name: TalkExpireThreadMembers :many
DELETE FROM talk_thread_members WHERE room_id = @room_id AND root_seq = ANY(@seqs::bigint[]) RETURNING root_seq, user_id;

-- name: TalkExpireThreads :exec
DELETE FROM talk_threads WHERE room_id = @room_id AND root_seq = ANY(@seqs::bigint[]);

-- Replies just emptied that somebody had not read count as read: those
-- after their read point in the thread; and never more is unread than there
-- is left.
-- name: TalkExpireReadReplies :exec
UPDATE talk_thread_members tm SET read_replies = greatest(
    tm.read_replies + (
        SELECT count(*) FROM talk_messages y
        WHERE y.room_id = tm.room_id AND y.ref = tm.root_seq AND y.ref > 0 AND y.kind = 0 AND y.seq = ANY(@seqs::bigint[])
          AND (SELECT count(*) FROM talk_messages z WHERE z.room_id = y.room_id AND z.ref = y.ref AND z.ref > 0 AND z.kind IN (0, 1) AND z.seq <= y.seq) > tm.read_replies),
    t.replies - (SELECT count(*) FROM talk_messages y WHERE y.room_id = tm.room_id AND y.ref = tm.root_seq AND y.ref > 0 AND y.kind = 1))
FROM talk_threads t
WHERE tm.room_id = @room_id AND tm.root_seq = ANY(@roots::bigint[]) AND t.room_id = tm.room_id AND t.root_seq = tm.root_seq;

-- The members to tell, each with how many messages are gone for them.
-- name: TalkExpiredFor :many
SELECT m.user_id, (r.expired + (SELECT count(*) FROM talk_removed g WHERE g.user_id = m.user_id AND g.room_id = r.id))::bigint AS gone,
       EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = m.user_id AND g.room_id = r.id)::boolean AS own,
       (m.read_msgs + (SELECT count(*) FROM talk_messages x WHERE x.room_id = r.id AND x.kind = 0 AND x.ref = 0 AND x.seq > m.read_seq AND x.num > m.read_msgs) >= r.msgs)::boolean AS read
FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id WHERE m.room_id = $1;

-- A message of a chat another server numbers that had expired before it came
-- here: only its place, as TalkExpire leaves one.
-- name: TalkPutExpired :exec
WITH r AS (
    UPDATE talk_rooms tr SET last_seq = @seq, msgs = greatest(@num::bigint, tr.msgs + 1), expired = tr.expired + 1
    WHERE tr.id = @room_id AND tr.host <> '' AND tr.last_seq < @seq RETURNING tr.id
)
INSERT INTO talk_messages (room_id, seq, sender_id, client_id, kind, gen, body, num, created_at)
SELECT r.id, @seq, 0, @client_id, 0, 0, ''::bytea, @num::bigint, @at FROM r ON CONFLICT DO NOTHING;

-- Copies of another server's files, a day after they were fetched: what is
-- opened again is fetched again, while that server still has it.
-- name: TalkExpireCopies :exec
UPDATE talk_attachments a SET data = ''::bytea, expires_at = NULL
WHERE a.host_id <> 0 AND a.expires_at IS NOT NULL AND a.expires_at <= now()
  AND NOT EXISTS (SELECT 1 FROM legal_holds h WHERE h.user_id = a.uploader_id);

-- Files whose time has come; a held person's stay.
-- name: TalkExpireFiles :execrows
DELETE FROM talk_attachments a
WHERE a.host_id = 0 AND a.expires_at IS NOT NULL AND a.expires_at <= now()
  AND NOT EXISTS (SELECT 1 FROM legal_holds h WHERE h.user_id = a.uploader_id);
