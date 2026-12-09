-- +goose Up
-- A chat's title kept current as the conversation moves on (Maintainer,
-- 2026-12-09: docs/decisions.md, "Chat titles follow the conversation").
-- title_auto now means "named by Hearth, not by the person": the title
-- model's title keeps it true, so the chat can be named again later; a
-- person's rename sets it false, and nothing renames the chat after that.
-- When the title was last checked against the conversation, and how many
-- questions the chat had then: the next check waits for new questions
-- and a quiet gap (internal/copilot, retitle.go). NULL and 0: never
-- checked. Expand only: new columns the previous release neither reads
-- nor writes.
ALTER TABLE copilot_chats
    ADD COLUMN title_checked_at    timestamptz,
    ADD COLUMN title_checked_turns integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE copilot_chats DROP COLUMN title_checked_at, DROP COLUMN title_checked_turns;
