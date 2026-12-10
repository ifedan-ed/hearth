-- +goose Up
-- A direct chat or Note to self put out of one person's list (internal/
-- talk rooms.go Hide) until a new message comes: hidden_upto is the
-- room's count of written messages (talk_rooms.msgs) when it was hidden,
-- and the list shows the room again once msgs is past it. Kept against
-- the count, not cleared by each send, so a send stays the statements it
-- was. NULL: shown.
--
-- Expand only: a nullable column.
ALTER TABLE talk_members ADD COLUMN hidden_upto bigint;

-- +goose Down
ALTER TABLE talk_members DROP COLUMN hidden_upto;
