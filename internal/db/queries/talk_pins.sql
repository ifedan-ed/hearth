-- Pinned messages (internal/talk pins.go; migration 00212).

-- Pins a written message of the room that is not deleted; pinning it
-- again keeps the first pin (and counts). No row: no such message.
-- name: TalkPin :execrows
INSERT INTO talk_pins (room_id, seq, pinned_by)
SELECT m.room_id, m.seq, @pinned_by::bigint FROM talk_messages m
WHERE m.room_id = @room_id AND m.seq = @seq AND m.kind = 1
  AND NOT EXISTS (SELECT 1 FROM talk_messages d WHERE d.room_id = m.room_id AND d.kind = 3 AND d.ref = m.seq)
ON CONFLICT (room_id, seq) DO UPDATE SET pinned_by = talk_pins.pinned_by;

-- name: TalkUnpin :execrows
DELETE FROM talk_pins WHERE room_id = $1 AND seq = $2;

-- A room's pins (a deleted message's left out), newest pin first, each with its message as stored
-- (sealed, or plain in a Standard room), so a device draws the pinned bar
-- without fetching the messages one by one.
-- name: TalkPins :many
SELECT p.seq, p.pinned_by, p.pinned_at, m.sender_id, m.kind, m.ref, m.gen, m.body, m.created_at
FROM talk_pins p JOIN talk_messages m ON m.room_id = p.room_id AND m.seq = p.seq
WHERE p.room_id = @room_id AND p.seq > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0)
  AND (m.ref = 0 OR m.ref > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0))
  AND NOT EXISTS (SELECT 1 FROM talk_messages d WHERE d.room_id = p.room_id AND d.kind = 3 AND d.ref = p.seq)
  AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = @room_id AND g.seq IN (m.seq, m.ref))
ORDER BY p.pinned_at DESC, p.seq DESC;
