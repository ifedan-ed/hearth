-- +goose Up
-- The Copilot drafts replies to new mail for a person who asks it to
-- (Settings, Copilot, "Draft replies to new mail"; docs/plans/
-- copilot-parity.md, section 6). Off until they switch it on: each new
-- message read costs a model call. The drafts wait in Drafts; nothing is
-- ever sent.
ALTER TABLE user_copilot ADD COLUMN draft_replies boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE user_copilot DROP COLUMN draft_replies;
