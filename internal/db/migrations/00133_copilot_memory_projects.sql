-- +goose Up
-- The Copilot's memory, a person's own instructions, and projects
-- (docs/plans/copilot-parity.md, section 7: "memory and projects").
--
-- instructions: what the person tells the Copilot for every chat ("answer
-- in British English", "I teach maths in Lagos"), written by them in
-- Settings, Copilot. memory: what the Copilot keeps about them between
-- chats (update_memory), Markdown, at most 4,000 characters, which they
-- see, edit and clear in the same place; memory_on switches its use and
-- its keeping off together. Both are read in the turn's one settings
-- statement, so a send makes no statement more.
ALTER TABLE user_copilot
    ADD COLUMN instructions text NOT NULL DEFAULT '' CHECK (length(instructions) <= 4000),
    ADD COLUMN memory       text NOT NULL DEFAULT '' CHECK (length(memory) <= 4000),
    ADD COLUMN memory_on    boolean NOT NULL DEFAULT true;

-- A chat folder is a project when it has instructions or files: every
-- chat in it (or in a folder inside it) is told them. files are the
-- person's files the project names, as {id, name, path} when added (the
-- model reads them by path, as the person, when a question needs them;
-- a file moved since is found again by name).
ALTER TABLE copilot_folders
    ADD COLUMN instructions text NOT NULL DEFAULT '' CHECK (length(instructions) <= 4000),
    ADD COLUMN files        jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE copilot_folders DROP COLUMN files, DROP COLUMN instructions;
ALTER TABLE user_copilot DROP COLUMN memory_on, DROP COLUMN memory, DROP COLUMN instructions;
