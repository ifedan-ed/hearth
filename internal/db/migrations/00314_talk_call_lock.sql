-- +goose Up
-- Two more things a host sets in a Talk call (internal/talk moderation.go).
-- locked: nobody new comes in. board: whether those who do not host the
-- call may draw on its whiteboard.
ALTER TABLE talk_call_rules
    ADD COLUMN locked boolean NOT NULL DEFAULT false,
    ADD COLUMN board  boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE talk_call_rules DROP COLUMN locked, DROP COLUMN board;
