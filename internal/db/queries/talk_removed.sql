-- Messages a person removed for themselves (internal/talk remove.go;
-- migration 00290). Every read of messages for a person leaves out these
-- and what refers to them.

-- Removes messages for the person; those there are no more, and those
-- already removed, are passed over. Only lines a chat shows (a written
-- message, a notice): an edit or a reaction goes with its message. Gives
-- the ones removed now.
-- name: TalkRemove :many
INSERT INTO talk_removed (user_id, room_id, seq)
SELECT @user_id::bigint, m.room_id, m.seq FROM talk_messages m
WHERE m.room_id = @room_id AND m.seq = ANY(@seqs::bigint[]) AND m.kind IN (1, 5)
ON CONFLICT DO NOTHING RETURNING seq;

-- A thread goes for the person with the message that began it. Gives the threads the person was in.
-- name: TalkRemoveThreads :many
DELETE FROM talk_thread_members WHERE room_id = @room_id AND user_id = @user_id AND root_seq = ANY(@seqs::bigint[]) RETURNING root_seq;

-- Replies just removed that the person had not read count as read: those
-- standing after their read point in the thread.
-- name: TalkRemoveReadReplies :exec
UPDATE talk_thread_members tm SET read_replies = tm.read_replies + (
    SELECT count(*) FROM talk_messages y
    WHERE y.room_id = tm.room_id AND y.ref = tm.root_seq AND y.kind = 1 AND y.seq = ANY(@seqs::bigint[])
      AND (SELECT count(*) FROM talk_messages z WHERE z.room_id = y.room_id AND z.ref = y.ref AND z.kind IN (0, 1) AND z.seq <= y.seq) > tm.read_replies)
WHERE tm.room_id = @room_id AND tm.user_id = @user_id
  AND tm.root_seq IN (SELECT x.ref FROM talk_messages x WHERE x.room_id = @room_id AND x.seq = ANY(@seqs::bigint[]) AND x.kind = 1 AND x.ref > 0);

-- The messages just removed by the thread they are in (root 0: the
-- chat's own), with the replies the person still has in it, counted as
-- TalkMessagesBefore does.
-- name: TalkRemovedByThread :many
SELECT g.root, g.seqs,
       (CASE WHEN g.root = 0 THEN 0 ELSE (
           SELECT count(*) FROM talk_messages y WHERE y.room_id = @room_id AND y.ref = g.root AND y.ref > 0 AND y.kind = 1
             AND NOT EXISTS (SELECT 1 FROM talk_messages d
                             WHERE d.room_id = y.room_id AND d.ref = y.seq AND d.ref > 0 AND d.kind = 3 AND d.sender_id = y.sender_id)
             AND NOT EXISTS (SELECT 1 FROM talk_removed rm WHERE rm.user_id = @user_id AND rm.room_id = y.room_id AND rm.seq = y.seq)
       ) END)::bigint AS replies
FROM (SELECT (CASE WHEN x.kind IN (0, 1) THEN x.ref ELSE 0 END)::bigint AS root, array_agg(x.seq ORDER BY x.seq)::bigint[] AS seqs
      FROM talk_messages x WHERE x.room_id = @room_id AND x.seq = ANY(@seqs::bigint[]) GROUP BY 1) g
ORDER BY g.root;

-- name: TalkRemovedCount :one
SELECT (r.expired + (SELECT count(*) FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = r.id))::bigint FROM talk_rooms r WHERE r.id = @room_id;

-- What the person removed of a chat, and what expired in it (its emptied
-- place, kind 0), for a device catching up.
-- name: TalkRemovedSeqs :many
SELECT g.seq FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = @room_id
UNION SELECT x.seq FROM talk_messages x WHERE x.room_id = @room_id AND x.kind = 0 ORDER BY 1;

-- Which of the messages named are gone for the person (0: a guest, who
-- removes nothing): expired, deleted by their writer, or removed by the
-- person. A device asks it of the messages quoted by replies.
-- name: TalkGoneOf :many
SELECT s.seq::bigint FROM unnest(@seqs::bigint[]) AS s(seq)
WHERE NOT EXISTS (
    SELECT 1 FROM talk_messages m WHERE m.room_id = @room_id AND m.seq = s.seq AND m.kind IN (1, 5)
      AND NOT EXISTS (SELECT 1 FROM talk_messages d
                      WHERE d.room_id = m.room_id AND d.ref = m.seq AND d.ref > 0 AND d.kind = 3 AND d.sender_id = m.sender_id))
  OR EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = @room_id AND g.seq = s.seq)
ORDER BY 1;
