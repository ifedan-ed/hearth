-- +goose Up
-- A chat muted by one person (internal/talk rooms.go SetMuted): kept on
-- the server so it follows the person to every device (the web, Hearth
-- Talk on each phone); a muted chat's thread replies bring no
-- notification, so no push and nothing on the bell's count.
--
-- Expand only: a column with a default.
ALTER TABLE talk_members ADD COLUMN muted boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE talk_members DROP COLUMN muted;
