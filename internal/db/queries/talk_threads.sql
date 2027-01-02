-- Talk's threads and messages sent later (internal/talk threads.go,
-- scheduled.go). A thread's rows are kept by TalkSend (talk.sql).

-- A thread's root, its replies, the edits of and reactions on them, and
-- the deletions of its replies (so a reply deleted stays gone), oldest first,
-- after a sequence number (paging forward): index ranges of the
-- primary key and of talk_messages_ref. None when the person deleted the
-- chat with the root in it, or removed the root.
-- name: TalkThreadMessages :many
SELECT m.seq, m.sender_id, m.kind, m.ref, m.gen, m.body, m.created_at FROM talk_messages m
WHERE m.room_id = @room_id AND m.seq > @after::bigint AND m.kind <> 0
  AND @root::bigint > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0)
  AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = @room_id AND g.seq IN (@root::bigint, m.seq, m.ref)) AND (
    m.seq = @root::bigint
    OR (m.kind IN (1, 2, 4) AND m.ref = @root::bigint)
    OR (m.kind IN (2, 3, 4) AND m.ref > 0 AND m.ref IN (
        SELECT x.seq FROM talk_messages x WHERE x.room_id = @room_id AND x.kind = 1 AND x.ref = @root::bigint)))
ORDER BY m.seq LIMIT @lim;

-- A thread's count and the person's read point in it.
-- name: TalkThread :one
SELECT t.replies, t.last_at, coalesce(tm.read_replies, -1)::bigint AS read_replies
FROM talk_threads t
LEFT JOIN talk_thread_members tm ON tm.room_id = t.room_id AND tm.root_seq = t.root_seq AND tm.user_id = @user_id
WHERE t.room_id = @room_id AND t.root_seq = @root;

-- The threads the person is in, in rooms they are still in, the most
-- recent reply first, with the root (sealed) for its line. shown: the
-- replies not deleted, as the chat's pages count them (talk.sql
-- TalkMessagesBefore); replies, every one written, is what the person's
-- read point is kept against.
-- name: TalkMyThreads :many
SELECT t.room_id, t.root_seq, t.replies, t.last_at, tm.read_replies, rt.sender_id, rt.gen, rt.body, rt.created_at,
       (SELECT count(*) FROM talk_messages y WHERE y.room_id = t.room_id AND y.ref = t.root_seq AND y.ref > 0 AND y.kind = 1
          AND NOT EXISTS (SELECT 1 FROM talk_messages d
                          WHERE d.room_id = y.room_id AND d.ref = y.seq AND d.ref > 0 AND d.kind = 3 AND d.sender_id = y.sender_id)
          AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = tm.user_id AND g.room_id = y.room_id AND g.seq = y.seq))::bigint AS shown
FROM talk_thread_members tm
JOIN talk_members rm ON rm.room_id = tm.room_id AND rm.user_id = tm.user_id
JOIN talk_threads t ON t.room_id = tm.room_id AND t.root_seq = tm.root_seq AND t.root_seq > rm.cleared_seq
JOIN talk_messages rt ON rt.room_id = t.room_id AND rt.seq = t.root_seq
WHERE tm.user_id = $1
ORDER BY t.last_at DESC LIMIT 200;

-- Reading a thread one is in: every reply so far read (and so told of).
-- name: TalkThreadRead :one
UPDATE talk_thread_members tm SET read_replies = t.replies, notified_replies = greatest(tm.notified_replies, t.replies)
FROM talk_threads t
WHERE tm.room_id = @room_id AND tm.root_seq = @root AND tm.user_id = @user_id
  AND t.room_id = tm.room_id AND t.root_seq = tm.root_seq
RETURNING tm.read_replies;

-- Who in a thread has replies they neither read nor were told of, still
-- in its room: they are told once now (the job talk.thread_notify).
-- name: TalkThreadToNotify :many
UPDATE talk_thread_members tm SET notified_replies = t.replies
FROM talk_threads t, talk_members rm
WHERE tm.room_id = @room_id AND tm.root_seq = @root
  AND t.room_id = tm.room_id AND t.root_seq = tm.root_seq
  AND tm.notified_replies < t.replies AND tm.read_replies < t.replies
  AND rm.room_id = tm.room_id AND rm.user_id = tm.user_id
  -- A chat the person muted brings no notification (its replies still
  -- count in the thread).
  AND NOT rm.muted
  -- Somebody of another server is told there.
  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = tm.user_id AND u.kind = 'remote')
RETURNING tm.user_id, t.replies - tm.read_replies AS unread;

-- name: TalkRoomName :one
SELECT kind, name FROM talk_rooms WHERE id = $1;

-- A message to send later, in the room's current generation (the device
-- seals it now; generation 0 is a Standard room's, in the clear). Gives its id and time; the same message again (a resend
-- after a lost answer) gives the one kept.
-- name: TalkSchedule :one
INSERT INTO talk_scheduled (room_id, sender_id, client_id, ref, gen, body, send_at)
SELECT @room_id, @sender_id, @client_id, @ref, @gen, @body, @send_at
WHERE EXISTS (SELECT 1 FROM talk_rooms r WHERE r.id = @room_id AND r.gen = @gen AND r.standard = (@gen::integer = 0))
ON CONFLICT (room_id, sender_id, client_id) DO UPDATE SET updated_at = now()
RETURNING id, send_at;

-- The person's messages to send later in a room, soonest first.
-- name: TalkScheduledOf :many
SELECT id, ref, gen, body, send_at, stale FROM talk_scheduled
WHERE sender_id = $1 AND room_id = $2 ORDER BY send_at, id LIMIT 500;

-- A new text (sealed again) or time for one of the person's messages to
-- send later; the text in the room's current generation.
-- name: TalkScheduleEdit :one
UPDATE talk_scheduled s SET body = coalesce(sqlc.narg(body), s.body), client_id = coalesce(sqlc.narg(client_id), s.client_id),
    gen = coalesce(sqlc.narg(gen), s.gen), ref = coalesce(sqlc.narg(ref), s.ref),
    send_at = coalesce(sqlc.narg(send_at), s.send_at),
    stale = CASE WHEN sqlc.narg(body)::bytea IS NULL THEN s.stale ELSE false END, updated_at = now()
WHERE s.id = @id AND s.sender_id = @sender_id AND s.room_id = @room_id
  AND (sqlc.narg(gen)::integer IS NULL OR EXISTS (SELECT 1 FROM talk_rooms r WHERE r.id = @room_id AND r.gen = sqlc.narg(gen)::integer))
RETURNING id, send_at, stale;

-- name: TalkScheduleNow :execrows
UPDATE talk_scheduled SET send_at = now(), updated_at = now() WHERE id = $1 AND sender_id = $2 AND room_id = $3 AND NOT stale;

-- name: TalkScheduleDelete :execrows
DELETE FROM talk_scheduled WHERE id = $1 AND sender_id = $2 AND room_id = $3;

-- One message to send later, due now, held for its release (a second
-- instance releasing it at once skips it). One of somebody whose account
-- is disabled waits until it is enabled.
-- name: TalkScheduledDue :one
SELECT s.id, s.room_id, s.sender_id, s.client_id, s.ref, s.gen, s.body, r.far FROM talk_scheduled s JOIN talk_rooms r ON r.id = s.room_id
JOIN users u ON u.id = s.sender_id AND u.disabled_at IS NULL
WHERE s.id = $1 AND s.send_at <= now() AND NOT s.stale FOR UPDATE OF s SKIP LOCKED;

-- The messages due and not yet released (the sweep, for a release job
-- lost between the insert and its enqueue).
-- name: TalkScheduledDueIDs :many
SELECT s.id FROM talk_scheduled s JOIN users u ON u.id = s.sender_id AND u.disabled_at IS NULL
WHERE s.send_at <= now() AND NOT s.stale ORDER BY s.send_at LIMIT 500;

-- name: TalkScheduledGone :exec
DELETE FROM talk_scheduled WHERE id = $1;

-- name: TalkScheduledStale :exec
UPDATE talk_scheduled SET stale = true, updated_at = now() WHERE id = $1;

-- A written message of the chat that can be a thread's root.
-- name: TalkThreadRoot :one
SELECT seq FROM talk_messages WHERE room_id = $1 AND seq = $2 AND kind = 1 AND ref = 0;

-- A deletion just stored that names a reply: the reply's thread (its
-- root) and the replies in it not deleted, so every device's chat shows
-- the root's count without the reply (no row: the message deleted was
-- no reply). As TalkMessagesBefore counts them.
-- name: TalkDeletedReply :one
SELECT x.ref AS root,
       (SELECT count(*) FROM talk_messages y WHERE y.room_id = x.room_id AND y.ref = x.ref AND y.ref > 0 AND y.kind = 1
          AND NOT EXISTS (SELECT 1 FROM talk_messages d
                          WHERE d.room_id = y.room_id AND d.ref = y.seq AND d.ref > 0 AND d.kind = 3 AND d.sender_id = y.sender_id))::bigint AS shown
FROM talk_messages x WHERE x.room_id = @room_id AND x.seq = @seq AND x.kind = 1 AND x.ref > 0;
