-- +goose Up
-- Talk: reactions, and unread counts that count only what people wrote.
-- A reaction is a message (kind 4, docs/talk-format.md) and takes a
-- sequence number like any other, so last_seq - read_seq would count it
-- as unread. Instead every message carries num, how many written
-- messages (kind 1) the room had once it was stored; the room keeps the
-- running count (msgs) and each member the count at their read point
-- (read_msgs). Unread is msgs - read_msgs: two columns, no count.
ALTER TABLE talk_rooms ADD COLUMN msgs bigint NOT NULL DEFAULT 0;
ALTER TABLE talk_members ADD COLUMN read_msgs bigint NOT NULL DEFAULT 0;
ALTER TABLE talk_messages ADD COLUMN num bigint NOT NULL DEFAULT 0;

UPDATE talk_messages m SET num = x.n
FROM (SELECT room_id, seq, count(*) FILTER (WHERE kind = 1) OVER (PARTITION BY room_id ORDER BY seq) AS n FROM talk_messages) x
WHERE x.room_id = m.room_id AND x.seq = m.seq;
UPDATE talk_rooms r SET msgs = coalesce((SELECT max(num) FROM talk_messages t WHERE t.room_id = r.id), 0);
UPDATE talk_members b SET read_msgs = coalesce((SELECT t.num FROM talk_messages t WHERE t.room_id = b.room_id AND t.seq <= b.read_seq
    ORDER BY t.seq DESC LIMIT 1), 0);

-- +goose Down
ALTER TABLE talk_messages DROP COLUMN num;
ALTER TABLE talk_members DROP COLUMN read_msgs;
ALTER TABLE talk_rooms DROP COLUMN msgs;
