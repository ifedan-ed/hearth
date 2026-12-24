-- +goose Up
-- Files have no chats of their own any more (docs/decisions.md, "No chat
-- on files"). A file's chat in which somebody wrote, or has a message
-- waiting to be sent, becomes an ordinary private group named after the
-- file, with its members, keys and history as they are. One in which
-- nobody did goes.
--
-- Expand only: talk_rooms.file_id and the kind "file" stay for the
-- release before this one, which may still be running and may even make
-- another such room; the release after this one repeats these two
-- statements, then drops both (docs/todo.md, Talk).
DELETE FROM talk_rooms r WHERE r.kind = 'file' AND r.msgs = 0
  AND NOT EXISTS (SELECT 1 FROM talk_scheduled s WHERE s.room_id = r.id);
UPDATE talk_rooms SET kind = 'group', file_id = NULL WHERE kind = 'file';

-- The jobs that kept a file's chat to the file's readers.
DELETE FROM jobs WHERE kind IN ('talk.file_access', 'talk.file_access_sweep') AND state <> 'running';

-- +goose Down
-- Which file a chat was about is not kept: the groups stay groups.
SELECT 1;
