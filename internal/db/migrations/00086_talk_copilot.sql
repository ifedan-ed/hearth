-- +goose Up
-- Talk: the Copilot in a room (decisions.md, "The Copilot in a Talk
-- room"). Off by default; while on, a member's device may hand the
-- Copilot the room's recent messages it opened, and the server refuses
-- that request in any room where it is off.
ALTER TABLE talk_rooms ADD COLUMN copilot boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE talk_rooms DROP COLUMN copilot;
