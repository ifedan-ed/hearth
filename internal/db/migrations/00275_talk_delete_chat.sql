-- +goose Up
-- A chat deleted by one person (internal/talk deletechat.go;
-- docs/decisions.md, "Deleting a chat"): cleared_seq is the last message
-- of the room when they deleted it. Nothing up to it is given to them any
-- more, on any device; the other members keep theirs. 0: never deleted.
ALTER TABLE talk_members ADD COLUMN cleared_seq bigint NOT NULL DEFAULT 0;

-- A chat the person marked unread to come back to, whatever they have
-- read of it; reading it or writing in it takes the mark away.
ALTER TABLE talk_members ADD COLUMN unread_mark boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE talk_members DROP COLUMN unread_mark;
ALTER TABLE talk_members DROP COLUMN cleared_seq;
