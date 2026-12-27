-- +goose Up
-- A guest may turn their account into a member's by themselves
-- (internal/users member.go; docs/decisions.md, 2026-12-27, "A guest
-- becomes a member"), when an admin allows it.
--
-- Expand only: one new column with a default, which the release before
-- neither reads nor writes.
ALTER TABLE signin_settings ADD COLUMN guests_join boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE signin_settings DROP COLUMN guests_join;
